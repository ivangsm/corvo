// Minimal type declarations for Bun's built-in test runner.
// Keeps `vue-tsc --noEmit` working without adding @types/bun as a dependency.
declare module 'bun:test' {
  export function describe(label: string, fn: () => void): void
  export function test(label: string, fn: () => void | Promise<void>): void
  export function beforeAll(fn: () => void | Promise<void>): void
  export function afterAll(fn: () => void | Promise<void>): void
  export function beforeEach(fn: () => void | Promise<void>): void
  export function afterEach(fn: () => void | Promise<void>): void

  export interface Matchers<T> {
    toBe(expected: T): void
    toEqual(expected: unknown): void
    toBeNull(): void
    toBeUndefined(): void
    toBeDefined(): void
    toBeTruthy(): void
    toBeFalsy(): void
    toContain(expected: unknown): void
    toContainEqual(expected: unknown): void
    toHaveLength(length: number): void
    toBeInstanceOf(expected: unknown): void
    toBeGreaterThan(expected: number): void
    toBeGreaterThanOrEqual(expected: number): void
    toBeLessThan(expected: number): void
    toBeLessThanOrEqual(expected: number): void
    toThrow(expected?: unknown): void
    toMatch(expected: string | RegExp): void
    readonly not: Matchers<T>
  }

  export function expect<T>(value: T): Matchers<T>
}
