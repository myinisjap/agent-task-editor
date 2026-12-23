import { test, expect } from '@playwright/test'
import { deflateSync } from 'node:zlib'
import { randomBytes } from 'node:crypto'

// Runs against the built Docker stack: checks the nginx CSP lets blob: images
// display, a >1 MB image gets through nginx's body limit, and no CSP
// violations are reported on Board, New Task or the Task page.

function crc32(buf: Buffer): number {
  let c = ~0
  for (const b of buf) {
    c ^= b
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1))
  }
  return ~c >>> 0
}

function chunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4)
  len.writeUInt32BE(data.length)
  const body = Buffer.concat([Buffer.from(type), data])
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(body))
  return Buffer.concat([len, body, crc])
}

/** A decodable RGBA PNG of random noise (does not compress), > 2 MB. */
function noisePng(size = 800): Buffer {
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(size, 0)
  ihdr.writeUInt32BE(size, 4)
  ihdr[8] = 8
  ihdr[9] = 6
  const raw = Buffer.alloc((size * 4 + 1) * size)
  for (let y = 0; y < size; y++) randomBytes(size * 4).copy(raw, y * (size * 4 + 1) + 1)
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', deflateSync(raw, { level: 0 })),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

test('attached image displays, 2 MB upload works, no CSP violations', async ({ page }) => {
  const png = noisePng()
  expect(png.length).toBeGreaterThan(2 * 1024 * 1024)

  await page.addInitScript(() => {
    const w = window as unknown as { __csp: string[] }
    w.__csp = []
    document.addEventListener('securitypolicyviolation', (e) => w.__csp.push(`${e.violatedDirective} ${e.blockedURI}`))
  })
  const consoleCsp: string[] = []
  page.on('console', (m) => {
    if (/content security policy/i.test(m.text())) consoleCsp.push(m.text())
  })
  const violations = () => page.evaluate(() => (window as unknown as { __csp: string[] }).__csp)

  await page.goto('board')
  await expect(page.getByText('Not ready', { exact: true }).first()).toBeVisible({ timeout: 20_000 })
  expect(await violations()).toEqual([])

  await page.getByRole('button', { name: '+ Add task' }).click()
  const title = `E2E attachment ${Date.now()}`
  await page.getByPlaceholder('Short task description').fill(title)
  const repoSelect = page.getByTestId('new-task-repo-select')
  if (await repoSelect.locator('option', { hasText: 'e2e-demo-repo' }).count()) {
    await repoSelect.selectOption({ label: 'e2e-demo-repo' })
  }

  await page.locator('input[type="file"]').setInputFiles({ name: 'noise.png', mimeType: 'image/png', buffer: png })
  const preview = page.getByAltText('noise.png')
  await expect(preview).toBeVisible()
  await expect.poll(() => preview.evaluate((e) => (e as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)
  expect(await violations()).toEqual([])

  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await expect(page.getByPlaceholder('Short task description')).not.toBeVisible()
  await page.getByText(title, { exact: true }).click()
  await expect(page).toHaveURL(/\/tasks\/[^/]+$/)
  await expect(page.getByRole('heading', { name: title, exact: true })).toBeVisible()

  // Attachments render in the Details tab, not the default one.
  await page.getByRole('button', { name: 'Details', exact: true }).click()
  const attached = page.locator('img[src^="blob:"]').first()
  await expect(attached).toBeVisible()
  await expect.poll(() => attached.evaluate((e) => (e as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)

  expect(await violations()).toEqual([])
  expect(consoleCsp).toEqual([])
})
