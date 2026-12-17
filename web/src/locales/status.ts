export const outcomes = {
  issue: { succeeded: 'issue_success', failed: 'issue_failure' },
  publish: { succeeded: 'publish_complete', failed: 'publish_failure' },
  remote: { succeeded: 'remote_success', failed: 'remote_failure' },
} as const
