// The config of a notification channel, built from the create form's fields. The shapes are the Go structs
// in internal/notification/models.go (EmailConfig, WebhookConfig, SlackConfig). Whether a config is valid
// (an email needs a recipient, a webhook a URL) is the server's rule and its refusal text is shown as it
// comes: this builder only says what the user typed, so an empty required field is sent as empty.
// The edit form (ginsys/shelly-manager#783) starts from a channel's read config, where the server has masked
// the credentials; editFromConfig and buildEditConfig below say which are kept and which are replaced.

import type { ChannelType } from '@/api/notification'
import { LOST_MARK, lostAt } from '@/utils/config-form'

export interface ChannelFields {
  recipients: string
  subject: string
  webhookUrl: string
  method: string
  headers: { key: string; value: string }[]
  secret: string
  slackUrl: string
  slackChannel: string
  slackUsername: string
}

export const WEBHOOK_METHODS = ['POST', 'PUT', 'PATCH']

export function emptyChannelFields(): ChannelFields {
  return {
    recipients: '',
    subject: '',
    webhookUrl: '',
    method: 'POST',
    headers: [{ key: '', value: '' }],
    secret: '',
    slackUrl: '',
    slackChannel: '',
    slackUsername: ''
  }
}

// An optional field is left out when it is empty, as the Go structs omit it.
function optional(config: Record<string, unknown>, name: string, value: string) {
  const text = value.trim()
  if (text) config[name] = text
}

// The request goes through axios, whose config merge drops these three names from a body, so a header with
// one of them would be silently lost. They are refused here, where the user can see the row.
const UNSENDABLE_HEADER_NAMES = new Set(['__proto__', 'constructor', 'prototype'])

// Headers are a name-to-value object, so two rows with one name (HTTP names ignore case) would silently
// keep one of them: that is refused here too.
function headerObject(rows: ChannelFields['headers']): { headers?: Record<string, string>; error?: string } {
  const entries: [string, string][] = []
  const seen = new Set<string>()
  for (const row of rows) {
    const name = row.key.trim()
    if (!name) continue
    if (UNSENDABLE_HEADER_NAMES.has(name.toLowerCase())) return { error: `Header name ${name} cannot be used` }
    if (seen.has(name.toLowerCase())) return { error: `Header ${name} appears twice` }
    seen.add(name.toLowerCase())
    entries.push([name, row.value])
  }
  return { headers: Object.fromEntries(entries) }
}

export function buildChannelConfig(
  type: ChannelType,
  f: ChannelFields
): { config: Record<string, unknown>; error?: undefined } | { config?: undefined; error: string } {
  if (type === 'email') {
    const config: Record<string, unknown> = {
      recipients: f.recipients.split(/[\n,]/).map((r) => r.trim()).filter(Boolean)
    }
    optional(config, 'subject', f.subject)
    return { config }
  }
  if (type === 'webhook') {
    const { headers, error } = headerObject(f.headers)
    if (error) return { error }
    const config: Record<string, unknown> = { url: f.webhookUrl.trim(), method: f.method }
    if (headers && Object.keys(headers).length > 0) config.headers = headers
    if (f.secret) config.secret = f.secret
    return { config }
  }
  const config: Record<string, unknown> = { webhook_url: f.slackUrl.trim() }
  optional(config, 'channel', f.slackChannel)
  optional(config, 'username', f.slackUsername)
  return { config }
}

// The keys of a config that the server masks whole on every read (internal/notification/config_secrets.go).
// The server masks a slot only when it holds a value, so a masked key in a read means a stored credential.
const MASKED_SLOTS: Record<ChannelType, string[]> = {
  email: [],
  webhook: ['url', 'headers', 'secret'],
  slack: ['webhook_url']
}

// The keys the form shows. Every other key of a config (template, timeout, retries, icon_emoji) is not
// edited here and goes back as the read gave it, because a PUT replaces the whole config.
const OWNED_KEYS: Record<ChannelType, string[]> = {
  email: ['recipients', 'subject'],
  webhook: ['url', 'method', 'headers', 'secret'],
  slack: ['webhook_url', 'channel', 'username']
}

// The server compares a member name by Unicode simple case folding (encoding/json and strings.EqualFold). For
// the ASCII names the form compares, that is ASCII case plus two more spellings: the Kelvin sign (U+212A) for
// k, which toLowerCase handles, and the long s (U+017F) for s, which it does not. Upper then lower case would
// also turn the dotless i (U+0131) into i, which the server keeps apart, and drop a member that is not ours.
export function fold(name: string): string {
  return name.toLowerCase().replace(/ſ/g, 's')
}

function keyOf(config: Record<string, unknown>, name: string): string | undefined {
  return Object.keys(config).find((k) => fold(k) === name)
}

function textOf(config: Record<string, unknown>, name: string): string {
  const key = keyOf(config, name)
  const value = key === undefined ? undefined : config[key]
  return typeof value === 'string' ? value : ''
}

// The optional texts the server does not mask: a lost one reads as the mark, which is not shown.
const OPTIONAL_TEXTS: Record<ChannelType, string[]> = { email: ['subject'], webhook: [], slack: ['channel', 'username'] }

// The box of an e-mail channel's recipients. A lost address is the server's mark, which is not shown.
function shownRecipients(recipients: unknown): string {
  return Array.isArray(recipients) ? recipients.filter((r) => r !== LOST_MARK).join('\n') : ''
}

export interface ChannelEdit {
  fields: ChannelFields
  // Per masked slot: does the read hold a stored credential, and does the user keep it (the default).
  stored: Record<string, boolean>
  keep: Record<string, boolean>
}

// The state of the edit form for a channel's read config. A masked value is never put in an input.
export function editFromConfig(type: ChannelType, config: Record<string, unknown>): ChannelEdit {
  const fields = emptyChannelFields()
  const shown = (name: string) => (textOf(config, name) === LOST_MARK ? '' : textOf(config, name))
  if (type === 'email') {
    fields.recipients = shownRecipients(config[keyOf(config, 'recipients') ?? ''])
    fields.subject = shown('subject')
  } else if (type === 'webhook') {
    fields.method = textOf(config, 'method') || 'POST'
  } else {
    fields.slackChannel = shown('channel')
    fields.slackUsername = shown('username')
  }
  const stored: Record<string, boolean> = {}
  for (const slot of MASKED_SLOTS[type]) stored[slot] = textOf(config, slot) !== ''
  const keep = { ...stored }
  for (const name of OPTIONAL_TEXTS[type]) if (textOf(config, name) === LOST_MARK) keep[name] = true
  return { fields, stored, keep }
}

// The config to send for an edit: every key of the read that the form does not own, the form's own keys as
// typed, and for each kept slot the placeholder exactly as the server sent it, which the server takes back
// as the stored value. A replaced slot goes as typed, and an empty one goes as no key (or, for a required
// URL, as empty, and the server says why). A lost slot shows no "Keep" choice: with nothing typed the
// placeholder goes back, which keeps the mark, unless the person removed that optional value.
export function buildEditConfig(
  type: ChannelType,
  read: Record<string, unknown>,
  fields: ChannelFields,
  keep: Record<string, boolean>,
  lost: string[] = []
): ReturnType<typeof buildChannelConfig> {
  const kept = (slot: string) => keep[slot] && !lostAt(lost, slot)
  const typed: ChannelFields = { ...fields }
  if (kept('url')) typed.webhookUrl = ''
  if (kept('headers')) typed.headers = []
  if (kept('secret')) typed.secret = ''
  if (kept('webhook_url')) typed.slackUrl = ''
  const built = buildChannelConfig(type, typed)
  if (built.error !== undefined) return built

  const owned = new Set(OWNED_KEYS[type])
  const config: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(read)) {
    // A lost message text is left out: sent back it would keep the channel from sending.
    if (!owned.has(fold(key)) && !(fold(key) === 'template' && value === LOST_MARK)) config[key] = value
  }
  Object.assign(config, built.config)
  for (const slot of [...MASKED_SLOTS[type], ...OPTIONAL_TEXTS[type]]) {
    const key = keyOf(read, slot)
    if (key !== undefined && (kept(slot) || (lostAt(lost, slot) && keep[slot] && !config[slot]))) config[slot] = read[key]
  }
  // An untouched box leaves the recipients as read, a lost address among them.
  const recipients = keyOf(read, 'recipients')
  if (type === 'email' && recipients !== undefined && fields.recipients === shownRecipients(read[recipients])) {
    config.recipients = read[recipients]
  }
  return { config }
}
