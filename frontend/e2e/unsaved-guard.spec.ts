import { test, expect } from '@playwright/test'

// Leave guard on the YAML tab: an edit makes a sidebar/tab link ask first;
// Stay keeps the page and the text, Discard leaves.
test.describe('unsaved changes guard', () => {
  test('YAML tab asks before a link drops an edit', async ({ page }, testInfo) => {
    await page.goto('pipeline/workflow')

    // Readiness: the YAML has loaded (Save only enables once it has).
    const yaml = page.getByPlaceholder('Enter YAML…')
    await expect(yaml).toHaveValue(/\S/)
    await expect(page.getByRole('button', { name: 'Save' })).toBeEnabled()
    await expect(page.getByTestId('dirty-indicator')).toHaveCount(0)

    await yaml.click()
    await page.keyboard.press('ControlOrMeta+End')
    await page.keyboard.type('\n# unsaved edit')
    await expect(page.getByTestId('dirty-indicator')).toBeVisible()
    const edited = await yaml.inputValue()

    // On phones the off-canvas sidebar also holds a Board link, so use the bottom bar there.
    const nav = testInfo.project.name === 'mobile-chrome' ? page.getByRole('navigation', { name: 'Primary' }) : page
    const board = nav.getByRole('link', { name: 'Board' })

    await board.click()
    const dialog = page.getByRole('dialog', { name: 'Discard unsaved changes?' })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Stay' }).click()
    await expect(dialog).toBeHidden()
    await expect(page).toHaveURL(/\/pipeline\/workflow$/)
    await expect(yaml).toHaveValue(edited)

    await board.click()
    await page.getByRole('dialog', { name: 'Discard unsaved changes?' }).getByRole('button', { name: 'Discard changes' }).click()
    await expect(page).toHaveURL(/\/board$/)
  })
})
