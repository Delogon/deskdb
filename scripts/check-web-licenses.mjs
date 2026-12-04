#!/usr/bin/env node
// Licence allow-list for the web dependencies (docs/ARCHITECTURE.md section 4,
// item 1; the Go side is checked with go-licenses in the same CI job set).
//
//   node scripts/check-web-licenses.mjs            # reads `pnpm licenses list`
//   node scripts/check-web-licenses.mjs --stdin-prod prod.json --stdin-dev dev.json
//
// What ships in the web app (dependencies) may carry only the licences of the
// policy. Development tools (devDependencies) never ship, so a few more
// permissive or file-level copyleft licences are accepted for them. A package
// whose licence is outside the list needs an entry in
// .github/security/web-licence-exceptions.json with a reason and the date it
// was reviewed; an entry for a package that is no longer a dependency, or
// that is no longer needed, fails the check so the file does not grow stale.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

// ARCHITECTURE.md section 4, item 1.
export const SHIPPED = new Set([
  'MIT',
  'BSD-2-Clause',
  'BSD-3-Clause',
  'ISC',
  'Apache-2.0',
  'PostgreSQL',
])
// Tools that run on a developer's or CI machine only.
export const DEV_EXTRA = new Set([
  'MPL-2.0',
  '0BSD',
  'BlueOak-1.0.0',
  'Python-2.0',
  'Unlicense',
  'CC0-1.0',
])

// evaluate says whether an SPDX expression is satisfied by the allowed set:
// "A OR B" needs one side, "A AND B" needs both. Parentheses nest.
export function evaluate(expression, allowed) {
  const tokens = expression.replace(/[()]/g, ' $& ').trim().split(/\s+/).filter(Boolean)
  let pos = 0
  const parseOr = () => {
    let ok = parseAnd()
    while (tokens[pos]?.toUpperCase() === 'OR') {
      pos++
      const rhs = parseAnd()
      ok = ok || rhs
    }
    return ok
  }
  const parseAnd = () => {
    let ok = parseAtom()
    while (tokens[pos]?.toUpperCase() === 'AND') {
      pos++
      const rhs = parseAtom()
      ok = ok && rhs
    }
    return ok
  }
  const parseAtom = () => {
    const t = tokens[pos++]
    if (t === '(') {
      const ok = parseOr()
      pos++ // the closing parenthesis
      return ok
    }
    return t !== undefined && allowed.has(t.replace(/\+$/, ''))
  }
  const result = parseOr()
  return pos >= tokens.length && result
}

// check returns the problems found in the two `pnpm licenses list --json`
// documents: a map of licence to packages.
export function check(prod, dev, exceptions, allowedDevExtra = DEV_EXTRA) {
  const problems = []
  const used = new Set()
  const exception = new Map(exceptions.map((e) => [`${e.name}`, e]))
  const walk = (doc, allowed, kind) => {
    for (const [licence, packages] of Object.entries(doc)) {
      for (const pkg of packages) {
        if (evaluate(licence, allowed)) continue
        const e = exception.get(pkg.name)
        if (e && e.license === licence) {
          used.add(pkg.name)
          continue
        }
        problems.push(
          `${pkg.name} (${kind}) has the licence "${licence}", which the allow-list does not admit`,
        )
      }
    }
  }
  walk(prod, SHIPPED, 'shipped')
  walk(dev, new Set([...SHIPPED, ...allowedDevExtra]), 'development')
  for (const e of exceptions) {
    if (!e.name || !e.license || !e.reason || !/^\d{4}-\d{2}-\d{2}$/.test(e.reviewed ?? '')) {
      problems.push(
        `the exception for "${e.name}" needs name, license, reason and reviewed (YYYY-MM-DD)`,
      )
    } else if (!used.has(e.name)) {
      problems.push(`the exception for ${e.name} (${e.license}) is not needed any more: remove it`)
    }
  }
  return problems
}

function pnpmLicences(flag) {
  const out = execFileSync('pnpm', ['licenses', 'list', '--json', '--recursive', flag], {
    encoding: 'utf8',
    maxBuffer: 256 * 1024 * 1024,
  })
  return JSON.parse(out || '{}')
}

function main(argv) {
  const arg = (name) => argv[argv.indexOf(name) + 1]
  const prod = argv.includes('--stdin-prod')
    ? JSON.parse(readFileSync(arg('--stdin-prod'), 'utf8'))
    : pnpmLicences('--prod')
  const dev = argv.includes('--stdin-dev')
    ? JSON.parse(readFileSync(arg('--stdin-dev'), 'utf8'))
    : pnpmLicences('--dev')
  const exceptionsPath = new URL('../.github/security/web-licence-exceptions.json', import.meta.url)
  const exceptions = JSON.parse(readFileSync(exceptionsPath, 'utf8')).exceptions
  const count = (doc) => Object.values(doc).reduce((n, list) => n + list.length, 0)
  const problems = check(prod, dev, exceptions)
  console.log(`web licences: ${count(prod)} shipped and ${count(dev)} development packages checked`)
  for (const p of problems) console.error(`::error::${p}`)
  return problems.length === 0 ? 0 : 1
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  process.exit(main(process.argv.slice(2)))
}
