import { isID } from '../protocol'

/**
 * The only place that prepares SQL. Every statement binds the account ID as
 * parameter ?1, uses numbered parameters only, and must reference ?1, so a
 * query cannot be written without the account it belongs to.
 * test/sql-boundary.test.mjs checks that no SQL exists outside src/db/.
 */
export class Statements {
  constructor(
    private readonly db: D1Database,
    readonly accountID: string,
  ) {
    if (!isID(accountID)) throw new TypeError('Invalid sync account ID')
  }

  prepare(sql: string, ...params: unknown[]): D1PreparedStatement {
    assertAccountScoped(sql)
    return this.db.prepare(sql).bind(this.accountID, ...params)
  }

  batch<T = unknown>(statements: D1PreparedStatement[]) {
    return this.db.batch<T>(statements)
  }
}

export function assertAccountScoped(sql: string) {
  // Strip string literals so a JSON path such as '$.task' is not mistaken
  // for a parameter.
  const code = sql.replace(/'(?:[^']|'')*'/g, "''")
  if (/\?(?!\d)/.test(code))
    throw new Error('Sync SQL must use numbered parameters')
  if (!/\baccount_id\b/.test(code) || !/\?1(?!\d)/.test(code))
    throw new Error('Sync SQL must be scoped to the account in ?1')
}
