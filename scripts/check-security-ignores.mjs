#!/usr/bin/env node
// The vulnerability waivers in .github/security must each carry a reason and an
// expiry date at most 90 days from today, and none may be expired. The scanners
// stop honouring an expired waiver on their own; this check also refuses a
// waiver without a date, and one dated far into the future.
import { readFileSync } from 'node:fs'

const MAX_DAYS = 90
const today = new Date(new Date().toISOString().slice(0, 10))
const problems = []

function checkDate(file, id, value) {
  const date = new Date(value)
  if (!value || Number.isNaN(date.getTime())) {
    problems.push(`${file}: ${id} has no valid expiry date`)
    return
  }
  const days = (date - today) / 86_400_000
  if (days < 0)
    problems.push(
      `${file}: the waiver for ${id} expired on ${value}: fix the vulnerability or renew it with a new reason`,
    )
  else if (days > MAX_DAYS)
    problems.push(`${file}: the waiver for ${id} runs more than ${MAX_DAYS} days (${value})`)
}

// osv-scanner.toml: [[IgnoredVulns]] tables.
{
  const file = '.github/security/osv-scanner.toml'
  const text = readFileSync(file, 'utf8').replace(/^\s*#.*$/gm, '')
  for (const block of text.split('[[IgnoredVulns]]').slice(1)) {
    const id = /^\s*id\s*=\s*"([^"]+)"/m.exec(block)?.[1] ?? '(no id)'
    if (!/^\s*reason\s*=\s*".+"/m.test(block)) problems.push(`${file}: ${id} has no reason`)
    checkDate(file, id, /^\s*ignoreUntil\s*=\s*(\d{4}-\d{2}-\d{2})/m.exec(block)?.[1])
  }
}

// trivyignore.yaml: a list of vulnerabilities, written in the plain form the
// file documents.
{
  const file = '.github/security/trivyignore.yaml'
  const text = readFileSync(file, 'utf8').replace(/^\s*#.*$/gm, '')
  for (const block of text.split(/^\s*- id:/m).slice(1)) {
    const id = block.split('\n')[0].trim()
    if (!/^\s*statement:\s*\S/m.test(block)) problems.push(`${file}: ${id} has no statement`)
    checkDate(file, id, /^\s*expired_at:\s*(\d{4}-\d{2}-\d{2})/m.exec(block)?.[1])
  }
}

for (const p of problems) console.error(`::error::${p}`)
process.exit(problems.length === 0 ? 0 : 1)
