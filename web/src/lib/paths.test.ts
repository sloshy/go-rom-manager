import { describe, expect, it } from 'vitest'
import { joinPath, sourceLabel, splitPath } from './paths'

describe('sourceLabel', () => {
  it('returns the trailing path segment', () => {
    expect(sourceLabel('/roms/console-a/usa')).toBe('usa')
    expect(sourceLabel('/roms')).toBe('roms')
  })

  it('ignores trailing slashes', () => {
    expect(sourceLabel('/roms/console-a/')).toBe('console-a')
  })

  it('handles empty input', () => {
    expect(sourceLabel('')).toBe('')
  })
})

describe('splitPath and joinPath', () => {
  it.each([
    ['/d', '/d', ''],
    ['/d/a/b', '/d', 'a/b'],
    ['/a/b', '/', 'a/b'],
    ['C:\\d\\a\\b', 'C:\\d', 'a/b'],
    ['E:\\a', 'E:\\', 'a'],
  ])('round-trips %s under %s', (full, root, sub) => {
    expect(splitPath(full, ['/other', root])).toEqual({ root, sub })
    expect(joinPath(root, sub)).toBe(full)
  })

  it('returns null outside every root', () => {
    expect(splitPath('/dd/a', ['/d'])).toBeNull()
    expect(splitPath('/old', [])).toBeNull()
  })
})
