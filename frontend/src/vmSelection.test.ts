import { describe, expect, it } from 'vitest'

import { initialSelection, selectedVM } from './vmSelection'

const a = { id: 'a' }
const b = { id: 'b' }

describe('selectedVM', () => {
  it('returns the selected guest while it is visible', () => {
    expect(selectedVM([a, b], 'b')).toBe(b)
  })

  it('does not fall back to another guest when the selection is filtered out', () => {
    expect(selectedVM([b], 'a')).toBeUndefined()
    expect(selectedVM([], 'a')).toBeUndefined()
  })

  it('selects nothing until a guest is chosen', () => {
    expect(selectedVM([a, b], '')).toBeUndefined()
  })
})

describe('initialSelection', () => {
  it('picks the first visible guest once', () => {
    expect(initialSelection([a, b], '')).toBe('a')
    expect(initialSelection([], '')).toBe('')
  })

  it('keeps an existing selection even when it is no longer visible', () => {
    expect(initialSelection([b], 'a')).toBe('a')
  })
})
