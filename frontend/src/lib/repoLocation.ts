import type { Repo } from '../api/client'

/** Short, human-friendly location of a repo: owner/name, host+path, or the local path. */
export function repoLocation(r: Pick<Repo, 'remote_url' | 'path'>): string {
  const url = (r.remote_url ?? '').trim()
  if (!url) return r.path
  let host = ''
  let path = ''
  const scp = /^(?:[^@/\s]+@)?([^:/\s]+):(?!\/\/)(.+)$/.exec(url)
  if (scp && !/^[a-z][a-z0-9+.-]*:\/\//i.test(url)) {
    host = scp[1]
    path = scp[2]
  } else {
    try {
      const u = new URL(url)
      host = u.host
      path = u.pathname
    } catch {
      return url
    }
  }
  path = path.replace(/^\/+|\/+$/g, '').replace(/\.git$/, '')
  if (path.split('/').length === 2) return path
  return path ? `${host}/${path}` : host
}
