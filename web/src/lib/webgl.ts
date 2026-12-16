// Can this browser draw the 3D globe at all? Checked once, before the globe
// chunk (three.js) is downloaded. With hardware acceleration off, browsers
// either fall back to software WebGL (slow but works) or have none.
let cached: boolean | undefined

export function hasWebGL(): boolean {
  if (cached === undefined) cached = detectWebGL()
  return cached
}

export function detectWebGL(): boolean {
  try {
    const canvas = document.createElement('canvas')
    return Boolean(canvas.getContext('webgl2') ?? canvas.getContext('webgl'))
  } catch {
    return false
  }
}

/** Tests only: forget the cached answer. */
export function resetWebGLCache() {
  cached = undefined
}
