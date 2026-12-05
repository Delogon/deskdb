// Rebuilds internal/auth/common_passwords.txt.gz (M5-S11): the block list of
// common passwords that passwords are checked against.
//
// Source: SecLists, Passwords/Common-Credentials/Pwdb_top-1000000.txt
// (https://github.com/danielmiessler/SecLists, MIT licence, (c) 2018 Daniel
// Miessler). Only entries of at least 12 characters are kept, because the
// password policy already refuses anything shorter. Entries are lower-cased,
// de-duplicated and sorted, so the file is deterministic.
//
// Usage: node scripts/gen-common-passwords.mjs path/to/Pwdb_top-1000000.txt
import { readFileSync, writeFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const input = process.argv[2]
if (!input) {
  console.error('usage: node scripts/gen-common-passwords.mjs Pwdb_top-1000000.txt')
  process.exit(2)
}
const minimum = 12
const seen = new Set()
for (const line of readFileSync(input, 'utf8').split('\n')) {
  const entry = line.replace(/\r$/, '').trim().toLowerCase()
  if ([...entry].length < minimum || entry.length > 64) continue
  if (/\p{Cc}/u.test(entry)) continue
  seen.add(entry)
}
const list = [...seen].sort()
const out = new URL('../internal/auth/common_passwords.txt.gz', import.meta.url)
writeFileSync(out, gzipSync(`${list.join('\n')}\n`, { level: 9 }))
console.log(`${list.length} passwords written`)
