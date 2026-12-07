import { useId } from 'react'
import {
  headingClassName,
  inputClassName,
  type OptionEditor,
  type Options,
  sectionClassName,
} from './types'

type RatingIcon = 'star' | 'heart' | 'thumbsUp' | 'flag' | 'flame'

export interface RatingDraft {
  max: number
  icon: RatingIcon
}

export const ratingOptions: OptionEditor<RatingDraft> = {
  parse: (options?: Options) => {
    const icon = options?.icon
    return {
      max:
        typeof options?.max === 'number' && Number.isFinite(options.max)
          ? Math.max(1, Math.min(10, Math.floor(options.max)))
          : 5,
      icon:
        icon === 'heart' || icon === 'thumbsUp' || icon === 'flag' || icon === 'flame'
          ? icon
          : 'star',
    }
  },
  build: ({ max, icon }) => ({ max, icon }),
  // A default above the new top rating is dropped.
  fitDefault: ({ max }, value) => {
    const current = Number(value.input)
    return value.input && Number.isFinite(current) && current > max
      ? { ...value, input: '' }
      : value
  },
  Editor: ({ draft, onChange, t }) => {
    const maxId = useId()
    const iconId = useId()
    return (
      <section className={sectionClassName}>
        <h2 className={headingClassName}>{t.fieldModalConfiguration}</h2>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label htmlFor={maxId} className="mb-1 block text-xs font-medium">
              {t.fieldRatingMax}
            </label>
            <input
              id={maxId}
              type="number"
              min={1}
              max={10}
              step={1}
              value={draft.max}
              onChange={(e) => {
                const val = Number.parseInt(e.target.value, 10)
                onChange({ ...draft, max: Number.isNaN(val) ? 5 : Math.max(1, Math.min(10, val)) })
              }}
              className={inputClassName}
            />
          </div>

          <div>
            <label htmlFor={iconId} className="mb-1 block text-xs font-medium">
              {t.fieldRatingIcon}
            </label>
            <select
              id={iconId}
              value={draft.icon}
              onChange={(e) => onChange({ ...draft, icon: e.target.value as RatingIcon })}
              className={inputClassName}
            >
              <option value="star">{t.ratingIconStar}</option>
              <option value="heart">{t.ratingIconHeart}</option>
              <option value="thumbsUp">{t.ratingIconThumbsUp}</option>
              <option value="flag">{t.ratingIconFlag}</option>
              <option value="flame">{t.ratingIconFlame}</option>
            </select>
          </div>
        </div>
      </section>
    )
  },
}
