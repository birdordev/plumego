import { z } from 'zod'
import { account, time } from '../../../shared/api/fields'
import { billingAmount, billingDigest, billingRevision, period, source } from '../schema'

const currency = z.string().regex(/^[A-Z]{3}$/)
const approvedAmount = z.string().regex(/^[+-]?[0-9]{1,32}(\.[0-9]{1,12})?$/)
const pullEvidence = z.strictObject({
  observation_sha256: billingDigest,
  completion_sha256: billingDigest.optional(),
  archive_sha256: billingDigest.optional(),
}).refine(({ completion_sha256, archive_sha256 }) => completion_sha256 !== undefined || archive_sha256 !== undefined)
const approval = z.strictObject({
  account, provider: z.enum(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs']),
  revision: billingRevision, report_sha256: billingDigest,
  pull_evidence: pullEvidence.nullish(),
  totals: z.array(z.strictObject({
    currency, billed_cost: approvedAmount, effective_cost: approvedAmount.nullish(),
  })).min(1).max(64),
})

const scope = { tenant: z.string().min(1), project: z.string().min(1), period, source }
export const closeManifestSchema = z.strictObject({ version: z.literal(1), ...scope, accounts: z.array(approval).min(1).max(64) })

const issues = z.array(z.string())
const accountResult = z.object({
  account, issue: z.string().optional(),
  current_report: z.object({ revision: billingRevision, sha256: billingDigest, rows: z.number().int().nonnegative() }).optional(),
  report: z.object({
    approved: approval.extend({ version: z.literal(1), ...scope }), report_sha256: billingDigest,
    verified_pull_evidence: pullEvidence.optional(),
    current: z.boolean(), rows: z.number().int().nonnegative(), passed: z.boolean(), issues,
    currencies: z.array(z.object({ currency, billed_cost: billingAmount.optional(), effective_cost: billingAmount.optional(), issues })),
  }).refine(({ approved, verified_pull_evidence: verified }) =>
    approved.pull_evidence
      ? verified?.observation_sha256 === approved.pull_evidence.observation_sha256 &&
        verified?.completion_sha256 === approved.pull_evidence.completion_sha256 &&
        verified?.archive_sha256 === approved.pull_evidence.archive_sha256
      : verified === undefined).optional(),
})

export const closeEvidenceSchema = z.object({
  ...scope, as_of: time, eligible_accounts: z.number().int().nonnegative(), manifest_sha256: billingDigest,
  accounts: z.array(accountResult), passed: z.boolean(),
})

export type CloseEvidence = z.infer<typeof closeEvidenceSchema>
