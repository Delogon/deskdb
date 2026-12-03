import { expect, it } from 'vitest'
import { permissionsOf } from './permissions'

it('allows only what the session lists, and nothing before it is known', () => {
  const unknown = permissionsOf(undefined)
  expect(unknown.can('workspace.read')).toBe(false)
  expect(unknown.readOnly).toBe(false)

  const viewer = permissionsOf({ role: 'viewer', capabilities: ['workspace.read', 'data.export'] })
  expect(viewer.can('data.export')).toBe(true)
  expect(viewer.can('records.write')).toBe(false)
  expect(viewer.readOnly).toBe(true)

  const editor = permissionsOf({
    role: 'editor',
    capabilities: ['workspace.read', 'records.write', 'schema.edit'],
  })
  expect(editor.can('schema.edit')).toBe(true)
  expect(editor.can('share.manage')).toBe(false)
  expect(editor.readOnly).toBe(false)
})
