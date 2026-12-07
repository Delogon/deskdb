import { useEffect, useState } from 'react'
import { type OptionEditor, type Options, sectionClassName } from './types'

/** The options of a lookup and of a rollup: which link field, which field behind it, and what to make of the records. */
export interface CalculationDraft {
  linkFieldId: string
  targetFieldId: string
  mode: string
}

const selectClassName = 'mt-1 block w-full rounded border p-2'

export const calculationOptions: OptionEditor<CalculationDraft> = {
  parse: (options?: Options) => ({
    linkFieldId: typeof options?.linkFieldId === 'string' ? options.linkFieldId : '',
    targetFieldId: typeof options?.targetFieldId === 'string' ? options.targetFieldId : '',
    mode: typeof options?.mode === 'string' ? options.mode : 'first',
  }),
  build: ({ linkFieldId, targetFieldId, mode }) => ({ linkFieldId, targetFieldId, mode }),
  onChoose: (draft, env) => ({ ...draft, mode: env.type === 'rollup' ? 'count' : 'first' }),
  Editor: ({ draft, onChange, env, t }) => {
    const [targetFields, setTargetFields] = useState<readonly { id: string; name: string }[]>([])
    const targetTableId = env.linkFields.find(
      (field) => field.id === draft.linkFieldId,
    )?.targetTableId
    const { loadTargetFields } = env
    useEffect(() => {
      let active = true
      setTargetFields([])
      if (targetTableId && loadTargetFields) {
        void loadTargetFields(targetTableId)
          .then((fields) => {
            if (active) setTargetFields(fields)
          })
          .catch(() => {
            if (active) setTargetFields([])
          })
      }
      return () => {
        active = false
      }
    }, [targetTableId, loadTargetFields])

    return (
      <section className={sectionClassName}>
        <label className="block text-xs font-medium">
          {t.lookupLinkField}
          <select
            value={draft.linkFieldId}
            onChange={(event) =>
              onChange({ ...draft, linkFieldId: event.target.value, targetFieldId: '' })
            }
            className={selectClassName}
          >
            <option value="">{t.lookupChooseField}</option>
            {env.linkFields.map((field) => (
              <option key={field.id} value={field.id}>
                {field.name}
              </option>
            ))}
          </select>
        </label>
        <label className="block text-xs font-medium">
          {t.lookupTargetField}
          <select
            value={draft.targetFieldId}
            onChange={(event) => onChange({ ...draft, targetFieldId: event.target.value })}
            className={selectClassName}
          >
            <option value="">{t.lookupChooseField}</option>
            {targetFields.map((field) => (
              <option key={field.id} value={field.id}>
                {field.name}
              </option>
            ))}
          </select>
        </label>
        <label className="block text-xs font-medium">
          {t.lookupResult}
          <select
            value={draft.mode}
            onChange={(event) => onChange({ ...draft, mode: event.target.value })}
            className={selectClassName}
          >
            {env.type === 'lookup' ? (
              <>
                <option value="first">{t.lookupFirst}</option>
                <option value="last">{t.lookupLast}</option>
                <option value="count">{t.aggCount}</option>
                <option value="join">{t.lookupJoin}</option>
              </>
            ) : (
              <>
                <option value="count">{t.aggCount}</option>
                <option value="sum">{t.aggSum}</option>
                <option value="average">{t.aggAverage}</option>
                <option value="min">{t.aggMin}</option>
                <option value="max">{t.aggMax}</option>
                <option value="all">{t.aggAll}</option>
                <option value="any">{t.aggAny}</option>
                <option value="concat">{t.aggConcat}</option>
                <option value="uniqueCount">{t.aggUniqueCount}</option>
              </>
            )}
          </select>
        </label>
      </section>
    )
  },
}
