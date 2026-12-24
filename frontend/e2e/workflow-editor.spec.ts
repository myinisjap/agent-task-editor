import { test, expect, type Page } from '@playwright/test'

// Editing a workflow on the Pipeline page and saving must leave every stage
// visible. React Flow hides a node (visibility: hidden) until it has been
// measured, and a controlled node array swapped on Save used to lose the
// measurements, which blanked the graph on the Design workflow most of the time.
const API_BASE = process.env.E2E_API_BASE_URL ?? 'http://localhost:8080/api/v1'

type WorkflowRow = { id: string; name: string; labels: Array<{ name: string }> | null }

async function workflowByName(name: string): Promise<WorkflowRow> {
  const all = (await (await fetch(`${API_BASE}/workflows`)).json()) as WorkflowRow[]
  const wf = all.find((w) => w.name === name)
  if (!wf) throw new Error(`seeded workflow "${name}" not found`)
  return wf
}

async function expectAllStagesVisible(page: Page, count: number) {
  const nodes = page.locator('.react-flow__node')
  await expect(nodes).toHaveCount(count)
  for (const node of await nodes.all()) await expect(node).toBeVisible()
}

for (const name of ['Default', 'Design']) {
  test(`stages stay visible after saving the ${name} workflow`, async ({ page }) => {
    test.setTimeout(90_000)
    await page.addInitScript(() => localStorage.setItem('board.onboarding.dismissed', 'true'))
    const wf = await workflowByName(name)
    const count = wf.labels?.length ?? 0
    expect(count).toBeGreaterThan(0)
    const first = wf.labels![0].name

    await page.goto('pipeline/overview')
    await page.getByLabel('Workflow').selectOption({ label: name })
    await expectAllStagesVisible(page, count)

    const save = async (displayName: string) => {
      await page.getByRole('button', { name: 'Edit workflow' }).click()
      await page.locator('.react-flow__node').first().click()
      await page.getByRole('region', { name: `Edit label ${first}` }).locator('#edit-display-name').fill(displayName)
      await page.getByRole('button', { name: 'Save' }).click()
      // The real readiness signal: the page left edit mode and shows Saved.
      await expect(page.getByRole('button', { name: 'Edit workflow' })).toBeVisible()
      await expect(page.getByText('Saved', { exact: true })).toBeVisible()
      await expectAllStagesVisible(page, count)
    }

    try {
      for (let i = 1; i <= 3; i++) await save(`E2E ${i}`)
    } finally {
      // Put the label back to its default display name.
      if (await page.getByRole('button', { name: 'Edit workflow' }).isVisible()) await save('')
    }
  })
}
