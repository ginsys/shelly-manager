import axios, { type InternalAxiosRequestConfig } from 'axios'
import { getAdminKey, requestAdminKey, rejectAdminKey } from './adminKey'
import { errorEnvelopeCode } from './errorBody'
import { noAdminKey, readAdminAuth, forgetAdminAuth } from './serverAuth'

const env: any = (import.meta as any)?.env || {}
const runtimeBase: string | undefined = (globalThis as any)?.window?.__API_BASE__

export const api = axios.create({
  baseURL: env.VITE_API_BASE || runtimeBase || '/api/v1',
  timeout: 10000,
})

// Inject bearer admin key if known (interim auth): the key the operator entered in this browser, else
// the development sources. See ./adminKey. A server that runs without a key gets none, so it is asked
// first; /version itself needs no key.
api.interceptors.request.use(async (config) => {
  if (config.url === '/version' || !getAdminKey()) return config
  await readAdminAuth()
  const adminKey = noAdminKey.value ? undefined : getAdminKey()
  if (adminKey) {
    config.headers = config.headers || {}
    ;(config.headers as any)['Authorization'] = `Bearer ${adminKey}`
  }
  return config
})

type RetryConfig = InternalAxiosRequestConfig & { _adminKeyRetried?: boolean }

// An admin 401 asks the operator for the key and retries the request once. Only the server's own
// admin guard counts: its envelope carries error.code UNAUTHORIZED in the body (axios sets its own
// error.code, so that field says nothing). A 401 from anything else never opens the dialog.
api.interceptors.response.use(
  (response) => response,
  async (error) => {
    const config = error?.config as RetryConfig | undefined
    if (error?.response?.status !== 401 || !config) throw error
    if ((await errorEnvelopeCode(error.response.data)) !== 'UNAUTHORIZED') throw error
    // The route contract test allows one use of the instance here: api.request(<ident>.config).

    // A server that asks for a key has one, whatever it said before.
    forgetAdminAuth()
    const sentKey = String((config.headers as any)?.Authorization ?? '').replace(/^Bearer /, '')
    if (config._adminKeyRetried) {
      // The key we just sent was refused: no loop, the next key is the operator's act.
      rejectAdminKey(sentKey)
      throw error
    }

    // A request sent before the operator entered a key (or with an older one) is refused late: the
    // current key is the one retry, with no second dialog.
    const current = getAdminKey()
    if (!(current && current !== sentKey)) {
      rejectAdminKey(sentKey) // the key is the refused one: it is not kept, whatever the dialog gets
      if (!(await requestAdminKey())) throw error
    }
    config._adminKeyRetried = true
    // The request interceptor puts the current key back, or none for a server that now has none.
    delete (config.headers as any)?.Authorization
    return api.request(error.config)
  },
)

// Pages log a failed request whole, so the error that leaves here carries no key. Registered after
// the retry above, which still needs the header to know which key was refused.
api.interceptors.response.use(undefined, (error) => {
  delete error?.config?.headers?.Authorization
  // The rotation request carries the new key in its body, set-up-with the typed passwords, a restore
  // the old encryption key, and a devices file can hold every password.
  const url = String(error?.config?.url ?? '')
  const secret = ['/admin/rotate-admin-key', '/import/restore', '/devices-file/check', '/devices-file/import']
  if (secret.includes(url) || url.endsWith('/set-up-with')) delete error.config.data
  return Promise.reject(error)
})

export default api
