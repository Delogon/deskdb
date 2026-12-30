import type { GridUser } from '@deskdb/grid'
import { createContext, useContext } from 'react'
import type { Field, Table } from '../../../lib/api/generated'
import type { PageProblem, PageVariable } from '../../../lib/api/pages'
import type { TableSummary } from '../../../lib/api/queries'

/** What the controls of the editor share. */
export interface EditorKit {
  baseId: string
  tables: readonly TableSummary[]
  users: readonly GridUser[]
  /** The variables that the page declares. */
  variables: readonly PageVariable[]
  /** Declares a variable, as part of the change made right before. */
  addVariable: (variable: PageVariable) => void
  /** Puts a filter block on the page, above another block, that sets the variable. */
  addFilterFor: (variable: string, blockId: string) => void
  /** Whether a block of the page sets the variable. */
  isSet: (variable: string) => boolean
}

export const EditorKitContext = createContext<EditorKit>({
  baseId: '',
  tables: [],
  users: [],
  variables: [],
  addVariable: () => {},
  addFilterFor: () => {},
  isSet: () => true,
})

export const useEditorKit = () => useContext(EditorKitContext)

/** What the controls of one block share. */
export interface BlockKit {
  blockId: string
  /** Changes with an undo: controls with text of their own start again. */
  revision: number
  problems: readonly PageProblem[]
  /** The tables that the block names, with their fields. */
  tables: ReadonlyMap<string, Table>
  field: (id: unknown) => Field | undefined
}

export const BlockKitContext = createContext<BlockKit>({
  blockId: '',
  revision: 0,
  problems: [],
  tables: new Map(),
  field: () => undefined,
})

export const useBlockKit = () => useContext(BlockKitContext)
