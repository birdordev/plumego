import { z } from 'zod'
import { time } from '../../../shared/api/fields'

export const operationReceiptSchema = z.object({ id: z.string().min(1) })
export const admissionReceiptSchema = operationReceiptSchema.extend({ status: z.string().min(1), created_at: time })
