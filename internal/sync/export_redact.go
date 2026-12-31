package sync

// RedactedValue is what an export writes in place of a sensitive value. It is never a credential,
// so an import must not store it.
const RedactedValue = "[REDACTED]"
