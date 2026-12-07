import { useId } from 'react'
import {
  headingClassName,
  inputClassName,
  type OptionEditor,
  type Options,
  sectionClassName,
} from './types'

type LinkRelation = 'oneToMany' | 'manyToMany'
type LinkDeleteBehavior = 'clearReference' | 'blockDelete'

/** The options of a link field, as the server takes and reports them. */
export interface LinkDraft {
  targetTableId: string
  relation: LinkRelation
  deleteBehavior: LinkDeleteBehavior
  hierarchy: boolean
}

export const linkOptions: OptionEditor<LinkDraft> = {
  parse: (options?: Options) => ({
    targetTableId: typeof options?.targetTableId === 'string' ? options.targetTableId : '',
    relation: options?.relation === 'oneToMany' ? 'oneToMany' : 'manyToMany',
    deleteBehavior: options?.deleteBehavior === 'blockDelete' ? 'blockDelete' : 'clearReference',
    hierarchy: options?.hierarchy === true,
  }),
  build: (draft, ctx) => ({
    targetTableId: draft.targetTableId,
    relation: draft.relation,
    deleteBehavior: draft.deleteBehavior,
    // Only a link from the table to itself can be a hierarchy.
    ...(draft.hierarchy && draft.targetTableId === ctx.tableId ? { hierarchy: true } : {}),
  }),
  validate: (draft, t) => (draft.targetTableId ? undefined : t.fieldModalLinkTargetRequired),
  // With one table to choose from there is nothing to choose.
  onChoose: (draft, env) =>
    env.tables.length === 1 && env.tables[0]
      ? { ...draft, targetTableId: env.tables[0].id }
      : draft,
  Editor: ({ draft, onChange, env, t }) => {
    const targetId = useId()
    const relationId = useId()
    const deleteId = useId()
    const hierarchyId = useId()
    return (
      <section className={sectionClassName}>
        <h2 className={headingClassName}>{t.fieldModalConfiguration}</h2>
        <div>
          <label htmlFor={targetId} className="mb-1 block text-xs font-medium">
            {t.fieldModalLinkTargetTable}
          </label>
          <select
            id={targetId}
            required
            value={draft.targetTableId}
            onChange={(e) => onChange({ ...draft, targetTableId: e.target.value })}
            className={inputClassName}
          >
            <option value="" disabled>
              {t.fieldModalLinkTargetRequired}
            </option>
            {env.tables.map((table) => (
              <option key={table.id} value={table.id}>
                {table.name}
                {table.id === env.tableId ? ` (${t.fieldModalLinkThisTable})` : ''}
              </option>
            ))}
            {draft.targetTableId &&
            !env.tables.some((table) => table.id === draft.targetTableId) ? (
              <option value={draft.targetTableId}>{t.fieldModalLinkTargetRequired}</option>
            ) : null}
          </select>
        </div>
        <div>
          <label htmlFor={relationId} className="mb-1 block text-xs font-medium">
            {t.fieldModalLinkRelation}
          </label>
          <select
            id={relationId}
            value={draft.relation}
            onChange={(e) => onChange({ ...draft, relation: e.target.value as LinkRelation })}
            className={inputClassName}
          >
            <option value="manyToMany">{t.fieldModalLinkRelationManyToMany}</option>
            <option value="oneToMany">{t.fieldModalLinkRelationOneToMany}</option>
          </select>
        </div>
        <div>
          <label htmlFor={deleteId} className="mb-1 block text-xs font-medium">
            {t.fieldModalLinkDeleteBehavior}
          </label>
          <select
            id={deleteId}
            value={draft.deleteBehavior}
            onChange={(e) =>
              onChange({ ...draft, deleteBehavior: e.target.value as LinkDeleteBehavior })
            }
            className={inputClassName}
          >
            <option value="clearReference">{t.fieldModalLinkDeleteClear}</option>
            <option value="blockDelete">{t.fieldModalLinkDeleteBlock}</option>
          </select>
        </div>
        {draft.targetTableId === env.tableId ? (
          <div>
            <label htmlFor={hierarchyId} className="flex items-center gap-2 text-xs font-medium">
              <input
                id={hierarchyId}
                type="checkbox"
                checked={draft.hierarchy}
                onChange={(e) => onChange({ ...draft, hierarchy: e.target.checked })}
              />
              {t.fieldModalLinkHierarchy}
            </label>
            <p className="mt-1 text-xs text-[var(--db-text-muted)]">
              {t.fieldModalLinkHierarchyHint}
            </p>
          </div>
        ) : null}
      </section>
    )
  },
}
