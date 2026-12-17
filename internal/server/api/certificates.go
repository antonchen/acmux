package api

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"acmux/internal/server/config"
	"acmux/internal/server/store"
)

var domainProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.VerifyDNSLength(true))

type certificateInput struct {
	Name         *string  `json:"name"`
	Domains      []string `json:"domains"`
	DNSAccountID int64    `json:"dns_account_id"`
	CAAccountIDs []int64  `json:"ca_account_ids"`
	KeyType      string   `json:"key_type"`
	Enabled      *bool    `json:"enabled"`
	StorageIDs   []int64  `json:"storage_ids"`
}

func (input certificateInput) normalize(creating bool) (store.Certificate, []string, bool) {
	c := store.Certificate{Enabled: true, KeyType: "EC384", StorageIDs: []int64{}}
	c.DNSAccountID = input.DNSAccountID
	c.CAAccountIDs = input.CAAccountIDs
	if input.Name != nil {
		c.Name = *input.Name
	}
	if input.KeyType != "" {
		c.KeyType = input.KeyType
	}
	if input.Enabled != nil {
		c.Enabled = *input.Enabled
	}
	if input.StorageIDs != nil {
		c.StorageIDs = input.StorageIDs
	}
	if len(input.Domains) == 0 {
		return c, nil, false
	}
	if input.Name != nil && (c.Name == "" || !config.ValidName(c.Name)) {
		return c, nil, false
	}
	switch c.KeyType {
	case "EC384", "EC256", "RSA2048", "RSA4096":
	default:
		return c, nil, false
	}
	seen := make(map[string]bool, len(input.Domains))
	var wildcardBases []string
	mainDomain := ""
	for i, rawDomain := range input.Domains {
		wildcard := strings.HasPrefix(rawDomain, "*.")
		if strings.Contains(rawDomain, "*") && !wildcard {
			return c, nil, false
		}
		name := strings.TrimSuffix(strings.ToLower(strings.TrimPrefix(rawDomain, "*.")), ".")
		name, err := domainProfile.ToASCII(name)
		if err != nil || name == "" || strings.HasSuffix(name, ".") {
			return c, nil, false
		}
		if _, err := netip.ParseAddr(name); err == nil {
			return c, nil, false
		}
		registrable, err := publicsuffix.EffectiveTLDPlusOne(name)
		if err != nil {
			return c, nil, false
		}
		if mainDomain != "" && mainDomain != registrable {
			return c, nil, false
		}
		mainDomain = registrable
		if i == 0 && creating && input.Name == nil {
			c.Name = name
		}
		normalized := name
		if wildcard {
			normalized = "*." + name
			wildcardBases = append(wildcardBases, name)
		}
		if !seen[normalized] {
			seen[normalized] = true
			c.Domains = append(c.Domains, normalized)
		}
	}
	addedDomains := []string{}
	for _, name := range wildcardBases {
		if !seen[name] {
			seen[name] = true
			addedDomains = append(addedDomains, name)
			c.Domains = append(c.Domains, name)
		}
	}
	slices.Sort(addedDomains)
	if creating && !config.ValidName(c.Name) {
		return c, nil, false
	}
	return c, addedDomains, true
}

func (s *Server) createCertificate(w http.ResponseWriter, r *http.Request) {
	var input certificateInput
	if !decode(r, &input) {
		invalid(w)
		return
	}
	c, _, ok := input.normalize(true)
	if !ok {
		invalid(w)
		return
	}
	result, err := store.CreateCertificate(r.Context(), s.DB, c)
	if err != nil {
		failure(w, err)
		return
	}
	s.Engine.Wake()
	s.writeCertificate(w, r, 201, result.ID, result.TaskIDs)
}

func (s *Server) writeCertificate(w http.ResponseWriter, r *http.Request, status int, certID int64, tasks []store.TaskIDs) {
	var raw string
	if err := s.DB.QueryRowContext(r.Context(), certQuery+" WHERE c.id=?", certID).Scan(&raw); err != nil {
		failure(w, err)
		return
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &detail); err != nil {
		failure(w, err)
		return
	}
	var issuers []map[string]json.RawMessage
	if err := json.Unmarshal(detail["issuers"], &issuers); err != nil {
		failure(w, err)
		return
	}
	byIssuer := make(map[int64][]int64, len(tasks))
	for _, item := range tasks {
		byIssuer[item.IssuerID] = item.IDs
	}
	for _, issuer := range issuers {
		var id int64
		if err := json.Unmarshal(issuer["issuer_id"], &id); err != nil {
			failure(w, err)
			return
		}
		ids := byIssuer[id]
		if ids == nil {
			ids = []int64{}
		}
		rawIDs, err := json.Marshal(ids)
		if err != nil {
			failure(w, err)
			return
		}
		issuer["task_ids"] = rawIDs
	}
	rawIssuers, err := json.Marshal(issuers)
	if err != nil {
		failure(w, err)
		return
	}
	detail["issuers"] = rawIssuers
	data, err := json.Marshal(detail)
	if err != nil {
		failure(w, err)
		return
	}
	respond(w, status, json.RawMessage(data))
}
