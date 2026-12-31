import { test, expect } from '@playwright/test'

// nginx must gzip static assets and proxied API responses (see nginx.conf).
test('nginx gzips JS assets and API responses', async ({ request }) => {
  const gz = { 'Accept-Encoding': 'gzip' }
  const html = await (await request.get('', { headers: gz })).text()
  const asset = html.match(/\/tasks\/assets\/[^"']+\.js/)?.[0]
  expect(asset, 'index.html references a JS asset').toBeTruthy()

  const js = await request.get(asset!, { headers: gz })
  expect(js.ok()).toBe(true)
  expect(js.headers()['content-encoding']).toBe('gzip')
  expect(js.headers()['vary']).toContain('Accept-Encoding')
  expect(js.headers()['cache-control']).toContain('immutable')

  const plain = await request.get(asset!, { headers: { 'Accept-Encoding': 'identity' } })
  expect(plain.headers()['content-encoding']).toBeUndefined()

  const api = await request.get('api/v1/workflows', { headers: gz })
  expect(api.ok()).toBe(true)
  expect(api.headers()['content-encoding']).toBe('gzip')
})
