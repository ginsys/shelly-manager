<template>
  <template v-if="type === 'email'">
    <div class="form-group">
      <label>Recipients:</label>
      <p v-if="isLost('recipients')" class="lost" data-testid="channel-lost-recipients">{{ NOT_SAVED }}</p>
      <textarea
        v-model="fields.recipients"
        :required="!isLost('recipients')"
        rows="3"
        class="form-input"
        placeholder="One address per line, or separated by commas"
        data-testid="channel-recipients"
      />
    </div>
    <div class="form-group">
      <label>Subject (optional):</label>
      <p v-if="isLost('subject')" class="lost" data-testid="channel-lost-subject">{{ textNote('subject', fields.subject) }}</p>
      <input v-model="fields.subject" class="form-input" data-testid="channel-subject" @input="keep.subject = false" />
    </div>
  </template>
  <template v-else-if="type === 'webhook'">
    <div class="form-group">
      <label>URL:</label>
      <label v-if="stored.url && !isLost('url')" class="keep">
        <input v-model="keep.url" type="checkbox" data-testid="channel-keep-url" /> Keep the stored URL
      </label>
      <p v-if="isLost('url')" class="lost" data-testid="channel-lost-url">{{ NOT_SAVED }}</p>
      <input
        v-if="!keep.url || isLost('url')"
        v-model="fields.webhookUrl"
        :required="!isLost('url')"
        autocomplete="off"
        class="form-input"
        placeholder="https://"
        data-testid="channel-webhook-url"
      />
    </div>
    <div class="form-group">
      <label>Method:</label>
      <select v-model="fields.method" class="form-input" data-testid="channel-webhook-method">
        <option v-for="m in WEBHOOK_METHODS" :key="m" :value="m">{{ m }}</option>
      </select>
    </div>
    <div class="form-group">
      <label>Headers (optional):</label>
      <label v-if="stored.headers && !isLost('headers')" class="keep">
        <input v-model="keep.headers" type="checkbox" data-testid="channel-keep-headers" /> Keep the stored headers
      </label>
      <template v-if="isLost('headers')">
        <p v-if="keep.headers" class="lost" data-testid="channel-lost-headers">{{ NOT_SAVED }}</p>
        <p v-else-if="!fields.headers.some((row) => row.key)" class="lost" data-testid="channel-lost-headers">{{ DROPPED }}</p>
        <!-- Offered while nothing is typed: what stands in the boxes is what a save sends. -->
        <button v-if="keep.headers && !fields.headers.some((row) => row.key || row.value)" type="button" class="link-button" data-testid="channel-drop-headers" @click="keep.headers = false">
          Remove these headers
        </button>
      </template>
      <template v-if="!keep.headers || isLost('headers')">
        <div v-for="(row, i) in fields.headers" :key="i" class="header-row">
          <input v-model="row.key" placeholder="Name" class="form-input" data-testid="channel-header-name" />
          <input v-model="row.value" placeholder="Value" autocomplete="off" class="form-input" data-testid="channel-header-value" />
          <button type="button" class="secondary-button" data-testid="channel-remove-header" @click="fields.headers.splice(i, 1)">
            Remove
          </button>
        </div>
        <button
          type="button"
          class="secondary-button"
          data-testid="channel-add-header"
          @click="fields.headers.push({ key: '', value: '' })"
        >
          Add header
        </button>
      </template>
    </div>
    <div class="form-group">
      <label>Secret (optional, signs the payload):</label>
      <label v-if="stored.secret && !isLost('secret')" class="keep">
        <input v-model="keep.secret" type="checkbox" data-testid="channel-keep-secret" /> Keep the stored secret
      </label>
      <template v-if="isLost('secret')">
        <p v-if="keep.secret" class="lost" data-testid="channel-lost-secret">{{ NOT_SAVED }}</p>
        <p v-else-if="!fields.secret" class="lost" data-testid="channel-lost-secret">{{ DROPPED }}</p>
        <button v-if="keep.secret && !fields.secret" type="button" class="link-button" data-testid="channel-drop-secret" @click="keep.secret = false">
          Remove this secret
        </button>
      </template>
      <input
        v-if="!keep.secret || isLost('secret')"
        v-model="fields.secret"
        type="password"
        autocomplete="off"
        class="form-input"
        data-testid="channel-webhook-secret"
      />
    </div>
  </template>
  <template v-else>
    <div class="form-group">
      <label>Webhook URL:</label>
      <label v-if="stored.webhook_url && !isLost('webhook_url')" class="keep">
        <input v-model="keep.webhook_url" type="checkbox" data-testid="channel-keep-webhook_url" /> Keep the stored webhook URL
      </label>
      <p v-if="isLost('webhook_url')" class="lost" data-testid="channel-lost-webhook_url">{{ NOT_SAVED }}</p>
      <input
        v-if="!keep.webhook_url || isLost('webhook_url')"
        v-model="fields.slackUrl"
        :required="!isLost('webhook_url')"
        autocomplete="off"
        class="form-input"
        placeholder="https://hooks.slack.com/services/..."
        data-testid="channel-slack-url"
      />
    </div>
    <div class="form-group">
      <label>Channel (optional):</label>
      <p v-if="isLost('channel')" class="lost" data-testid="channel-lost-channel">{{ textNote('channel', fields.slackChannel) }}</p>
      <input
        v-model="fields.slackChannel"
        class="form-input"
        placeholder="#alerts"
        data-testid="channel-slack-channel"
        @input="keep.channel = false"
      />
    </div>
    <div class="form-group">
      <label>Username (optional):</label>
      <p v-if="isLost('username')" class="lost" data-testid="channel-lost-username">{{ textNote('username', fields.slackUsername) }}</p>
      <input v-model="fields.slackUsername" class="form-input" data-testid="channel-slack-username" @input="keep.username = false" />
    </div>
  </template>
</template>

<script setup lang="ts">
import type { ChannelType } from '@/api/notification'
import { WEBHOOK_METHODS, type ChannelFields } from '@/utils/channelConfig'
import { lostAt } from '@/utils/config-form'

// The config fields of one channel type, for the create form and the edit form. The server decides what is
// valid and says why when it refuses. In the edit form a credential the server stores is a "Keep the stored
// ..." choice, on by default: while it is on, its input is not rendered at all (a hidden required input
// would block the form's submit) and the form sends the placeholder back. A lost credential is not stored,
// so it has an empty input and no such choice.
// `fields`, `stored` and `keep` belong to the form that holds this component, which reads them when it
// submits. The create form passes only the first two.
const props = withDefaults(
  defineProps<{
    type: ChannelType
    fields: ChannelFields
    stored?: Record<string, boolean>
    keep?: Record<string, boolean>
    // The places of the channel whose saved value is gone.
    lost?: string[]
  }>(),
  { stored: () => ({}), keep: () => ({}), lost: () => [] }
)

const NOT_SAVED = 'Not saved here. Type it again.'
// An optional lost value can be let go: its "keep" is then off, and nothing is sent for it.
const DROPPED = 'Removed when you save.'
const isLost = (slot: string) => lostAt(props.lost, slot)
// An optional lost text stays while its box is not typed in, and is removed where it is left empty.
const textNote = (slot: string, text: string) => (props.keep[slot] || text.trim() ? NOT_SAVED : DROPPED)
</script>

<style scoped>
.form-group {
  margin-bottom: 12px;
}
.form-group label {
  display: block;
  margin-bottom: 4px;
  font-weight: 500;
}
.form-group .keep {
  font-weight: 400;
}
.lost {
  margin: 0 0 4px;
  color: #92400e;
  font-size: 13px;
}
.link-button {
  margin-bottom: 4px;
  padding: 0;
  border: none;
  background: none;
  color: #2563eb;
  font-size: 13px;
  cursor: pointer;
}
.link-button:hover {
  text-decoration: underline;
}
.form-input {
  box-sizing: border-box;
  width: 100%;
  padding: 8px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
}
.header-row {
  display: flex;
  gap: 8px;
  margin-bottom: 8px;
}
.secondary-button {
  padding: 8px 16px;
  background: #e5e7eb;
  border: none;
  border-radius: 6px;
  cursor: pointer;
}
.secondary-button:hover {
  background: #d1d5db;
}
</style>
