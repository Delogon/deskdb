// Ready examples for a connection string, as the server returns it
// (postgresql://user:password@host:port/database?sslmode=…).

/** The file name the CA certificate is saved under, and the examples read. */
export const CA_FILE = 'deskdb-ca.crt'

export interface Snippet {
  id: 'psql' | 'env' | 'python' | 'node'
  label: string
  code: string
}

/** A value inside single quotes of a POSIX shell. */
const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`

/**
 * The examples. With a CA certificate they check the server against it; the
 * query is one that every login may run.
 */
export function snippetsFor(url: string, hasCa: boolean): Snippet[] {
  const u = new URL(url)
  const mode = u.searchParams.get('sslmode') ?? 'verify-full'
  const checks = mode === 'verify-full' || mode === 'verify-ca'
  if (hasCa && checks) u.searchParams.set('sslrootcert', CA_FILE)
  const full = u.toString()
  const ssl = !checks
    ? '{ rejectUnauthorized: false }'
    : hasCa
      ? `{ ca: readFileSync(${JSON.stringify(CA_FILE)}, 'utf8') }`
      : 'true'
  const node = [
    ...(hasCa && checks ? ["import { readFileSync } from 'node:fs'"] : []),
    "import pg from 'pg'",
    '',
    'const client = new pg.Client({',
    `  host: ${JSON.stringify(u.hostname.replace(/^\[|\]$/g, ''))},`,
    `  port: ${u.port || 5432},`,
    `  database: ${JSON.stringify(decodeURIComponent(u.pathname.slice(1)))},`,
    `  user: ${JSON.stringify(decodeURIComponent(u.username))},`,
    `  password: ${JSON.stringify(decodeURIComponent(u.password))},`,
    `  ssl: ${ssl},`,
    '})',
    'await client.connect()',
    "console.log((await client.query('SELECT current_user')).rows)",
    'await client.end()',
  ].join('\n')
  const python = [
    'import psycopg',
    '',
    `with psycopg.connect(${JSON.stringify(full)}) as conn:`,
    '    print(conn.execute("SELECT current_user").fetchone())',
  ].join('\n')
  return [
    { id: 'psql', label: 'psql', code: `psql ${shellQuote(full)}` },
    { id: 'env', label: 'DATABASE_URL', code: `DATABASE_URL=${shellQuote(full)}` },
    { id: 'python', label: 'Python (psycopg)', code: python },
    { id: 'node', label: 'Node (pg)', code: node },
  ]
}
