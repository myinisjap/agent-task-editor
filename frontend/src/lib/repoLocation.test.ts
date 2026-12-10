import { describe, it, expect } from 'vitest'
import { repoLocation } from './repoLocation'

const p = '/srv/x'
describe('repoLocation', () => {
  it('https', () => expect(repoLocation({ remote_url: 'https://github.com/owner/name', path: p })).toBe('owner/name'))
  it('https .git', () => expect(repoLocation({ remote_url: 'https://github.com/owner/name.git', path: p })).toBe('owner/name'))
  it('ssh', () => expect(repoLocation({ remote_url: 'git@github.com:owner/name.git', path: p })).toBe('owner/name'))
  it('nested gitlab group', () =>
    expect(repoLocation({ remote_url: 'https://gitlab.com/group/sub/name.git', path: p })).toBe('gitlab.com/group/sub/name'))
  it('null remote', () => expect(repoLocation({ remote_url: null, path: p })).toBe(p))
  it('empty remote', () => expect(repoLocation({ remote_url: '', path: p })).toBe(p))
})
