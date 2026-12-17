import { computed, reactive, watch, type ComputedRef } from 'vue'
import type { Certificate, Issuer, IssueTarget } from '../../api/certs'

export function issueSelection(cert: Certificate, issuer: Issuer) {
  const target: IssueTarget = { issuer_id: issuer.issuer_id, name: cert.name, ca: issuer.ca }
  return { target, enabled: cert.enabled }
}

export function useIssuerSelection(page: ComputedRef<Certificate[]>, onStale: () => void) {
  const selected = reactive(new Map<number, ReturnType<typeof issueSelection>>())
  const visibleIssuers = computed(() => page.value.flatMap(cert => cert.issuers))
  const visible = computed(() => new Map(page.value.flatMap(cert =>
    cert.issuers.map(issuer => [issuer.issuer_id, { cert, issuer }] as const))))
  const selectedOnPage = computed(() => [...visible.value.values()].filter(({ issuer }) => selected.has(issuer.issuer_id)))
  const offPage = computed(() => selected.size - selectedOnPage.value.length)

  watch(visible, rows => {
    let stale = false
    for (const [id, { cert, issuer }] of rows) {
      const previous = selected.get(id)
      if (!previous) continue
      if (previous.target.name !== cert.name || previous.target.ca !== issuer.ca) {
        selected.delete(id)
        stale = true
      } else if (previous.enabled !== cert.enabled) {
        selected.set(id, issueSelection(cert, issuer))
      }
    }
    if (stale) onStale()
  })

  function selection(issuers: Issuer[]) {
    const count = issuers.filter(issuer => selected.has(issuer.issuer_id)).length
    return count > 0 && (count === issuers.length ? true : 'indeterminate')
  }

  function select(issuers: Issuer[], checked: boolean) {
    for (const issuer of issuers) {
      const row = visible.value.get(issuer.issuer_id)
      if (!checked) selected.delete(issuer.issuer_id)
      else if (row) selected.set(issuer.issuer_id, issueSelection(row.cert, issuer))
    }
  }

  function keepPage() {
    for (const id of selected.keys()) if (!visible.value.has(id)) selected.delete(id)
  }

  return { selected, visibleIssuers, selectedOnPage, offPage, selection, select, keepPage }
}
