export class StaleTemplateError extends Error {
  current: Record<string, any>
  constructor(message: string, current: Record<string, any>) {
    super(message)
    this.name = 'StaleTemplateError'
    this.current = current
  }
}

export class StaleOverridesError extends Error {
  current: Record<string, any> | null
  revision: number
  constructor(message: string, current: Record<string, any> | null, revision: number) {
    super(message)
    this.name = 'StaleOverridesError'
    this.current = current
    this.revision = revision
  }
}
