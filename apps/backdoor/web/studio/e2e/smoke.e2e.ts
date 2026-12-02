import { expect, test } from '@playwright/test';

// Smoke curto, roda em chromium/firefox/webkit (ver playwright.config.ts): só confirma que o
// Studio carrega e a navegação principal existe, sem exercitar fluxo de negócio.
test('loadsShellWithMainNavigation', async ({ page }) => {
  await page.goto('/studio/');

  await expect(page.getByText('Studio')).toBeVisible();
  for (const rotulo of ['Concierge', 'Casos de uso', 'Recursos', 'Conteúdo', 'Avançado']) {
    await expect(page.getByRole('link', { name: rotulo })).toBeVisible();
  }
});
