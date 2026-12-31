/**
 * Display helpers for source/destination directory paths. The backend
 * always hands us absolute, cleaned paths (POSIX-style on the platforms
 * we target), so a short label is just the trailing path segment.
 */

/**
 * Return the trailing segment of a directory path for compact display
 * (e.g. "/roms/console-a/usa" → "usa"). Trailing slashes are ignored. The
 * full path is the empty string's fallback so a label always renders.
 */
export function sourceLabel(path: string): string {
  if (!path) return ''
  const trimmed = path.replace(/[/\\]+$/, '')
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'))
  return idx >= 0 ? trimmed.slice(idx + 1) || trimmed : trimmed
}

/** The separator a server path uses; only Windows roots lack a leading slash. */
const separatorOf = (root: string) => (root.startsWith('/') ? '/' : '\\')

const withSeparator = (root: string) => {
  const sep = separatorOf(root)
  return root.endsWith(sep) ? root : root + sep
}

/**
 * Split a folder into the root that contains it and the '/'-separated
 * path below that root, or return null if it is under none of the roots.
 */
export function splitPath(fullPath: string, roots: string[]): { root: string; sub: string } | null {
  for (const root of roots) {
    if (fullPath === root) return { root, sub: '' }
    const prefix = withSeparator(root)
    if (fullPath.startsWith(prefix)) {
      return { root, sub: fullPath.slice(prefix.length).split(separatorOf(root)).join('/') }
    }
  }
  return null
}

/** Inverse of splitPath. */
export function joinPath(root: string, sub: string): string {
  return sub ? withSeparator(root) + sub.split('/').join(separatorOf(root)) : root
}
