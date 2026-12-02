// Minimal xterm stand-ins for jsdom tests. Use via:
//   vi.mock('@xterm/xterm', async () => (await import('../test/xtermMock')).xtermModule)
//   vi.mock('@xterm/addon-fit', async () => (await import('../test/xtermMock')).fitModule)
//   vi.mock('@xterm/addon-web-links', async () => (await import('../test/xtermMock')).linksModule)
//   vi.mock('@xterm/xterm/css/xterm.css', () => ({}))
class FakeTerminal {
  cols = 80
  rows = 24
  options = {}
  buffer = { active: { baseY: 0, viewportY: 0, getLine: () => undefined } }
  loadAddon() {}
  open() {}
  write() {}
  focus() {}
  dispose() {}
  getSelection() { return '' }
  onData() { return { dispose() {} } }
  onSelectionChange() { return { dispose() {} } }
  onWriteParsed() { return { dispose() {} } }
}
class Noop { fit() {} }
export const xtermModule = { Terminal: FakeTerminal }
export const fitModule = { FitAddon: Noop }
export const linksModule = { WebLinksAddon: Noop }
