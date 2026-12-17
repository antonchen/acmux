package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"time"
)

// CertificatePreview describes the normalized configuration and its issuer changes.
type CertificatePreview struct {
	Cert    Certificate    `json:"cert"`
	Changes []IssuerChange `json:"changes"`
}

// IssuerChange describes scheduling and output changes for one CA directory.
type IssuerChange struct {
	CA                  string   `json:"ca"`
	IssuerID            *int64   `json:"issuer_id"`
	Instance            string   `json:"instance"` // add, keep, replace_account, remove
	Issue               string   `json:"issue"`    // unchanged, queue, manual
	Publish             string   `json:"publish"`  // unchanged, queue, extend, after_issue, manual
	RemoveLocalName     string   `json:"remove_local_name,omitempty"`
	WriteLocalName      string   `json:"write_local_name,omitempty"`
	StorageIDs          []int64  `json:"storage_ids"`
	RemovedStorageIDs   []int64  `json:"removed_storage_ids"`
	CancelledTasks      []string `json:"cancelled_tasks,omitempty"`
	CancelledStorageIDs []int64  `json:"cancelled_storage_ids"`
	ContinuingTasks     []string `json:"continuing_tasks,omitempty"`
}

type issuerState struct {
	id, accountID, issueID, publishID int64
	hasCert                           bool
	renewOn                           string
	issueStatus, publishStatus        string
	hasIssueWork                      bool
	attempts                          int
	publishWork                       PublishWork
	publishResults                    string
}

type issuerChange struct {
	preview     IssuerChange
	issuer      issuerState
	accountID   int64
	resetIssue  bool
	cancelIssue bool
	publish     *publishChange
}

type certificatePlan struct {
	cert    Certificate
	changes []issuerChange
}

// PreviewCertificate predicts creation for id zero and replacement otherwise.
// For replacements, the caller supplies the same DNS reference guard as for saving.
func PreviewCertificate(ctx context.Context, db *sql.DB, id int64, c Certificate, maxAttempts int, busy func(int64) bool) (CertificatePreview, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CertificatePreview{}, err
	}
	defer tx.Rollback()
	plan, err := planCertificate(ctx, tx, id, c, maxAttempts, busy, time.Now())
	if err != nil {
		return CertificatePreview{}, err
	}
	result := CertificatePreview{Cert: plan.cert, Changes: make([]IssuerChange, 0, len(plan.changes))}
	for _, item := range plan.changes {
		result.Changes = append(result.Changes, item.preview)
	}
	return result, nil
}

func planCertificate(ctx context.Context, tx *sql.Tx, id int64, c Certificate, maxAttempts int, busy func(int64) bool, now time.Time) (certificatePlan, error) {
	var old Certificate
	var previous map[string]issuerState
	if id != 0 {
		var domains, stores string
		err := tx.QueryRowContext(ctx, "SELECT name,domains,dns_account_id,key_type,enabled,storage_ids FROM certs WHERE id=?", id).
			Scan(&old.Name, &domains, &old.DNSAccountID, &old.KeyType, &old.Enabled, &stores)
		if err != nil {
			return certificatePlan{}, err
		}
		if err = json.Unmarshal([]byte(domains), &old.Domains); err != nil {
			return certificatePlan{}, err
		}
		if err = json.Unmarshal([]byte(stores), &old.StorageIDs); err != nil {
			return certificatePlan{}, err
		}
		if c.Name == "" {
			c.Name = old.Name
		}
		previous, err = loadIssuers(ctx, tx, id)
		if err != nil {
			return certificatePlan{}, err
		}
	}
	c.Domains = slices.Clone(c.Domains)
	slices.Sort(c.Domains)
	c.StorageIDs = append([]int64{}, c.StorageIDs...)
	slices.Sort(c.StorageIDs)
	accounts, err := c.references(ctx, tx, id)
	if err != nil {
		return certificatePlan{}, err
	}
	if id != 0 && old.DNSAccountID != c.DNSAccountID && (busy(old.DNSAccountID) || busy(c.DNSAccountID)) {
		return certificatePlan{}, ErrConflict
	}

	slices.Sort(old.Domains)
	issueChanged := !slices.Equal(old.Domains, c.Domains) || old.KeyType != c.KeyType
	renamed := old.Name != c.Name
	addedStores := difference(c.StorageIDs, old.StorageIDs)
	removedStores := difference(old.StorageIDs, c.StorageIDs)
	storageChanged := len(addedStores) > 0 || len(removedStores) > 0
	closing := old.Enabled && !c.Enabled
	opening := !old.Enabled && c.Enabled
	today := now.UTC().Format(time.DateOnly)
	plan := certificatePlan{cert: c, changes: make([]issuerChange, 0, len(accounts)+len(previous))}
	for _, account := range accounts {
		change := issuerChange{accountID: account.id, preview: IssuerChange{
			CA: account.alias, Instance: "add", Issue: "manual", Publish: "unchanged",
			StorageIDs: []int64{}, RemovedStorageIDs: []int64{}, CancelledStorageIDs: []int64{},
		}}
		issuer, exists := previous[account.alias]
		if !exists {
			if c.Enabled {
				change.preview.Issue = "queue"
				change.preview.Publish = "after_issue"
				change.preview.WriteLocalName = c.Name
				change.preview.StorageIDs = c.StorageIDs
			}
			plan.changes = append(plan.changes, change)
			continue
		}
		delete(previous, account.alias)
		change.issuer = issuer
		change.preview.IssuerID = &issuer.id
		change.preview.Instance = "keep"
		change.preview.Issue = "unchanged"
		change.preview.RemovedStorageIDs = removedStores
		accountChanged := account.id != issuer.accountID
		if accountChanged {
			change.preview.Instance = "replace_account"
		}
		change.resetIssue = issueChanged || accountChanged
		if change.resetIssue && issuer.issueStatus == "running" ||
			(renamed || storageChanged) && issuer.publishStatus == "running" {
			return certificatePlan{}, ErrConflict
		}
		if closing {
			if issuer.issueStatus == "running" {
				change.preview.ContinuingTasks = append(change.preview.ContinuingTasks, "issue")
			}
			if issuer.publishStatus == "running" {
				change.preview.ContinuingTasks = append(change.preview.ContinuingTasks, "publish")
			}
		}
		change.cancelIssue = (closing || change.resetIssue && !c.Enabled) && scheduled(issuer.issueStatus)
		if change.cancelIssue {
			change.preview.CancelledTasks = append(change.preview.CancelledTasks, "issue")
		}
		resume := opening && issuer.issueStatus != "running" && !scheduled(issuer.issueStatus) &&
			(!issuer.hasCert || issuer.renewOn == "" || issuer.renewOn <= today ||
				issuer.issueStatus == "failed" && issuer.attempts >= maxAttempts || issuer.hasIssueWork)
		switch {
		case c.Enabled && (change.resetIssue || resume):
			change.preview.Issue = "queue"
		case change.resetIssue:
			change.preview.Issue = "manual"
		}
		if renamed {
			change.preview.RemoveLocalName = old.Name
		}
		issueWillPublish := change.preview.Issue == "queue" ||
			issuer.issueStatus == "running" && (closing || renamed || len(addedStores) > 0)
		if err := change.planPublish(c, renamed, closing, issueWillPublish, addedStores, removedStores); err != nil {
			return certificatePlan{}, err
		}
		plan.changes = append(plan.changes, change)
	}
	for _, alias := range slices.Sorted(maps.Keys(previous)) {
		issuer := previous[alias]
		if issuer.issueStatus == "running" || issuer.publishStatus == "running" {
			return certificatePlan{}, ErrConflict
		}
		change := IssuerChange{CA: alias, IssuerID: &issuer.id, Instance: "remove",
			Issue: "unchanged", Publish: "unchanged", RemoveLocalName: old.Name,
			StorageIDs: []int64{}, RemovedStorageIDs: old.StorageIDs, CancelledStorageIDs: []int64{}}
		if scheduled(issuer.issueStatus) {
			change.CancelledTasks = append(change.CancelledTasks, "issue")
		}
		if scheduled(issuer.publishStatus) {
			change.CancelledTasks = append(change.CancelledTasks, "publish")
			change.CancelledStorageIDs = append(change.CancelledStorageIDs, issuer.publishWork.Pending...)
		}
		plan.changes = append(plan.changes, issuerChange{preview: change, issuer: issuer})
	}
	return plan, nil
}

func loadIssuers(ctx context.Context, tx *sql.Tx, certID int64) (map[string]issuerState, error) {
	rows, err := tx.QueryContext(ctx, `SELECT json_extract(a.directory,'$.alias'),i.id,i.ca_account_id,
 i.fullchain_pem IS NOT NULL,coalesce(i.renew_on,''),issue.id,issue.status,issue.work IS NOT NULL,issue.attempts,
 publish.id,publish.status,coalesce(publish.work,'{}'),publish.results
 FROM issuers i JOIN ca_accounts a ON a.id=i.ca_account_id
 JOIN jobs issue ON issue.issuer_id=i.id AND issue.kind='issue'
 JOIN jobs publish ON publish.issuer_id=i.id AND publish.kind='publish' WHERE i.cert_id=?`, certID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make(map[string]issuerState)
	for rows.Next() {
		var alias, work string
		var item issuerState
		if err := rows.Scan(&alias, &item.id, &item.accountID, &item.hasCert, &item.renewOn, &item.issueID,
			&item.issueStatus, &item.hasIssueWork, &item.attempts, &item.publishID, &item.publishStatus,
			&work, &item.publishResults); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(work), &item.publishWork); err != nil {
			return nil, err
		}
		items[alias] = item
	}
	return items, rows.Err()
}

func scheduled(status string) bool {
	return status == "queued" || status == "retry_wait"
}

func difference(list, other []int64) []int64 {
	result := []int64{}
	for _, id := range list {
		if !slices.Contains(other, id) {
			result = append(result, id)
		}
	}
	return result
}
