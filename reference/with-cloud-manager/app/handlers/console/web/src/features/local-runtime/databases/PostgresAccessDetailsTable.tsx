import type { z } from 'zod'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import type { postgresMembership, postgresEffective } from './postgres-access-schema'

type Effective = z.infer<typeof postgresEffective>

const membershipColumns = [
  translate('postgres_access.granted_role'), translate('postgres_access.member'), translate('postgres_access.grantor'),
  translate('postgres_access.admin_option'), translate('postgres_access.inherit_option'), translate('postgres_access.set_option'),
]
const effectiveColumns = [
  translate('ui.name'), translate('postgres_access.login'), 'CONNECT', 'CREATE', 'TEMPORARY',
]

export function PostgresMembershipTable({ memberships }: { memberships: z.infer<typeof postgresMembership>[] }) {
  return <ConsoleTable columns={membershipColumns} rows={memberships.map((edge) => ({
    key: [edge.role_oid, edge.member_oid, edge.grantor_oid].join('/'),
    cells: [edge.role, edge.member, edge.grantor, allowed(edge.admin_option),
      allowed(edge.inherit_option), allowed(edge.set_option)],
  }))} />
}

export function PostgresEffectiveTable({ entries }: { entries: Effective[] }) {
  return <>
    <p>{translate('postgres_access.effective_scope')}</p>
    <ConsoleTable columns={effectiveColumns} rows={entries.map((entry) => ({
      key: String(entry.role_oid),
      cells: [entry.role, allowed(entry.login), privilege(entry.connect), privilege(entry.create), privilege(entry.temporary)],
    }))} />
  </>
}

function allowed(value: boolean | undefined) {
  if (value === undefined) return translate('postgres_access.not_reported')
  return value ? translate('postgres_inventory.allowed') : translate('postgres_inventory.blocked')
}

function privilege(value: Effective['connect']) {
  const permission = allowed(value.allowed)
  if (!value.grant_option) return permission
  return <>{permission}<br />{translate('postgres_access.grant_option')}</>
}
