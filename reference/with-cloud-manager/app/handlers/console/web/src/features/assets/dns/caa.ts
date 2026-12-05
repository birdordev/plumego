import { z } from 'zod'

export const dnsCAACaps = { presentationLength: 272, huaweiValueCount: 50 } as const
export const dnsCAAExample = '0 issue "ca.example.com"'

// 表单检查记录的外层格式，属性语义和规范化由 API 统一校验。
export const dnsCAAValue = z.string().max(dnsCAACaps.presentationLength)
  .regex(/^(?:0|128)[ \t]+(?:issue|issuewild|iodef)[ \t]+(?:"[\x20-\x21\x23-\x5b\x5d-\x7e]*"|[\x21\x23-\x5b\x5d-\x7e]+)$/i)
