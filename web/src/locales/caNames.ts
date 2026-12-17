const names = new Map([
  ['actalis', 'Actalis'],
  ['google', 'Google Trust Services'],
  ['google_test', 'Google Trust Services (Test)'],
  ['letsencrypt', "Let's Encrypt"],
  ['letsencrypt_test', "Let's Encrypt (Staging)"],
  ['sslcom', 'SSL.com'],
  ['zerossl', 'ZeroSSL'],
])

export function caDisplayName(alias: string) {
  return names.get(alias) ?? alias
}
