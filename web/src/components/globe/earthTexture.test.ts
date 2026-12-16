import { describe, expect, it } from 'vitest'
import { unwrap } from './earthTexture'

describe('unwrap (antimeridian)', () => {
  it('leaves ordinary rings alone', () => {
    const ring = [[10, 10], [20, 10], [20, 20], [10, 10]]
    expect(unwrap(ring)).toBe(ring)
  })

  it('makes a crossing ring continuous', () => {
    const ring = [[178, 65], [-179, 65], [-179, 66], [178, 66], [178, 65]]
    expect(unwrap(ring)).toEqual([[178, 65], [181, 65], [181, 66], [178, 66], [178, 65]])
  })

  it('ignores the jump along the polar edge', () => {
    const ring = [[180, -84.7], [-180, -84.7], [-180, -90], [180, -90], [180, -84.7]]
    expect(unwrap(ring)).toBe(ring)
  })
})
