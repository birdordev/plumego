import { translate } from '../i18n/runtime'
import { z } from 'zod'

const messages: Record<number, string> = {
  400: translate('ui.check_the_highlighted_fields_and_try_again'), 401: translate('ui.your_session_has_expired_sign_in_again'),
  403: translate('ui.you_do_not_have_permission_to_do_this'), 409: translate('ui.this_action_conflicts_with_the_current_state_refresh_and_try_agai'),
  412: translate('ui.the_resource_has_changed_refresh_and_preview_it_again'), 413: translate('ui.the_request_is_too_large_reduce_the_batch_size'),
  422: translate('ui.export_more_than_2000_please_narrow_down_the_screening'), 429: translate('ui.the_project_does_not_have_enough_quota_for_this_request'),
}

export class ConsoleRequestError extends Error {
  constructor(readonly status: number, message: string) {
    super(message)
  }
}

type RequestOptions = {
  method?: string; body?: string; key?: string; match?: string | number
  csv?: boolean; stream?: boolean; signal?: AbortSignal
}

const envelope = z.object({ data: z.unknown() }).refine((result) => result.data !== undefined)

export function createRequester(getCSRF: () => string | undefined) {
  function request<T>(path: string, options: RequestOptions, schema: z.ZodType<T>): Promise<T>
  function request(path: string, options: RequestOptions & { csv: true; stream: true }): Promise<Response>
  function request(path: string, options: RequestOptions & { csv: true }): Promise<Blob>
  function request(path: string, options?: RequestOptions): Promise<unknown>
  function request(path: string, options: RequestOptions = {}, schema?: z.ZodType) {
    return send(path, options, schema, getCSRF)
  }
  return request
}

async function send(path: string, options: RequestOptions, schema: z.ZodType | undefined, getCSRF: () => string | undefined) {
  const { method = 'GET', body, key, match, csv, stream, signal } = options
  if (!path.startsWith('/') || new URL(path, location.origin).origin !== location.origin) {
    throw new Error(translate('ui.invalid_request_url'))
  }
  const headers = new Headers({ Accept: csv ? 'text/csv' : 'application/json' })
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  if (method !== 'GET' && method !== 'HEAD') {
    const csrf = getCSRF()
    if (csrf) headers.set('X-Console-CSRF', csrf)
  }
  if (key) headers.set('Idempotency-Key', key)
  if (match !== undefined) headers.set('If-Match', '"' + match + '"')

  let response: Response
  try {
    response = await fetch(path, { method, body, headers, signal, credentials: 'same-origin', redirect: 'error', cache: 'no-store' })
  } catch (error) {
    if (signal?.aborted) throw error
    throw new Error(translate('ui.the_connection_was_interrupted_check_your_network_and_try_again'))
  }
  if (!response.ok) {
    throw new ConsoleRequestError(response.status, messages[response.status] ?? translate('ui.service_request_failed'))
  }
  if (csv) {
    if (response.headers.get('Content-Type')?.split(';')[0] !== 'text/csv') throw new Error(translate('ui.invalid_csv_export_response'))
    return stream ? response : response.blob()
  }
  const payload = envelope.safeParse(await response.json().catch(() => undefined))
  if (!payload.success) throw new Error(translate('ui.invalid_api_response'))
  if (!schema) return payload.data.data
  const parsed = schema.safeParse(payload.data.data)
  if (!parsed.success) throw new Error(translate('ui.wrong_data_format_for_service_returns'))
  return parsed.data
}

export function requestErrorMessage(error: unknown) {
  return error instanceof Error ? error.message : translate('ui.the_request_cannot_be_completed_for_the_time_being_please_try_aga')
}
