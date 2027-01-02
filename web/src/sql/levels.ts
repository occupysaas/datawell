import type { CompatibleSchemas } from '../api/client'

export type Level = NonNullable<CompatibleSchemas['IamPermission']['permission_level']>
/** What a level allows, as a message key. */
export const levelNames: Partial<Record<Level, string>> = {
  CAN_VIEW: 'share.read', CAN_MANAGE_RUN: 'edit.startRuns', IS_OWNER: 'catalog.owner',
  CAN_READ: 'share.read', CAN_RUN: 'share.use', CAN_EDIT: 'share.edit', CAN_MANAGE: 'share.manage',
}
