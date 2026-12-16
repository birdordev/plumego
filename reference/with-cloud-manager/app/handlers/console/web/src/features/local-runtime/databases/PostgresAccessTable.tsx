import type { z } from 'zod'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { postgresGrant, postgresRole } from './postgres-access-schema'

const list = new Intl.ListFormat(consoleLocale)
const counts = new Intl.NumberFormat(consoleLocale)
const badges = {
  superuser: translate('postgres_access.superuser'),
  create_database: translate('postgres_access.create_database'),
  create_role: translate('postgres_access.create_role'),
  replication: translate('postgres_access.replication'),
  bypass_rls: translate('postgres_access.bypass_rls'),
}

const roleColumns = [translate('ui.name'), translate('postgres_access.login'), translate('postgres_access.attributes'), translate('postgres_inventory.limit')]
const grantColumns = [translate('postgres_access.grantee'), translate('postgres_access.grantor'), translate('postgres_access.privilege'), translate('postgres_access.grant_option')]

export function PostgresRoleTable({ roles }: { roles: z.infer<typeof postgresRole>[] }) {
  return <ConsoleTable columns={roleColumns} rows={roles.map((role) => {
    const attributes = (Object.keys(badges) as (keyof typeof badges)[]).filter((key) => role[key]).map((key) => badges[key])
    return { key: String(role.oid), cells: [role.name, allowed(role.login), attributes.length ? list.format(attributes) : null,
      role.connection_limit === -1 ? translate('postgres_inventory.unlimited') : counts.format(role.connection_limit)] }
  })} />
}

export function PostgresGrantTable({ grants }: { grants: z.infer<typeof postgresGrant>[] }) {
  return <ConsoleTable columns={grantColumns} rows={grants.map((grant) => ({
    key: [grant.grantee_oid, grant.grantor_oid, grant.privilege].join('/'),
    cells: [grant.grantee_oid === 0 ? translate('postgres_access.public') : grant.grantee, grant.grantor,
      grant.privilege, allowed(grant.grant_option)],
  }))} />
}

function allowed(value: boolean) {
  return value ? translate('postgres_inventory.allowed') : translate('postgres_inventory.blocked')
}
