// The page as it is being edited, with undo and redo inside the session.
import type { PageDocument } from '../../../lib/api/pages'

/** What a save writes. */
export interface Draft {
  name: string
  icon: string
  document: PageDocument
}

export interface History {
  past: Draft[]
  present: Draft
  future: Draft[]
  /** What the last change was, so that typing one word is one step. */
  last: { key: string; at: number } | null
  /**
   * Counts changes that did not come from the controls, such as an undo. The
   * controls that keep text of their own start again with each.
   */
  revision: number
}

const LIMIT = 100
/** Changes of the same property within this time are one step. */
export const TOGETHER = 1000

export const startHistory = (present: Draft): History => ({
  past: [],
  present,
  future: [],
  last: null,
  revision: 0,
})

export type HistoryAction =
  /** `key` names what was changed; changes with the same key soon after are one step. */
  | {
      type: 'change'
      to: (draft: Draft) => Draft
      key?: string
      /** Belongs to the change before it: one undo takes both back. */
      join?: boolean
      at?: number
    }
  /** A change that did not come from the control that shows it. */
  | { type: 'replace'; to: Draft }
  | { type: 'undo' }
  | { type: 'redo' }

export function historyReducer(state: History, action: HistoryAction): History {
  switch (action.type) {
    case 'change': {
      const present = action.to(state.present)
      if (present === state.present) return state
      const at = action.at ?? Date.now()
      const together =
        state.past.length > 0 &&
        (action.join ||
          (action.key !== undefined &&
            state.last?.key === action.key &&
            at - state.last.at < TOGETHER))
      return {
        ...state,
        past: together ? state.past : [...state.past, state.present].slice(-LIMIT),
        present,
        future: [],
        last: action.key === undefined ? null : { key: action.key, at },
      }
    }
    case 'replace':
      return {
        past: [...state.past, state.present].slice(-LIMIT),
        present: action.to,
        future: [],
        last: null,
        revision: state.revision + 1,
      }
    case 'undo': {
      const present = state.past.at(-1)
      if (!present) return state
      return {
        past: state.past.slice(0, -1),
        present,
        future: [state.present, ...state.future],
        last: null,
        revision: state.revision + 1,
      }
    }
    case 'redo': {
      const [present, ...future] = state.future
      if (!present) return state
      return {
        past: [...state.past, state.present],
        present,
        future,
        last: null,
        revision: state.revision + 1,
      }
    }
  }
}
