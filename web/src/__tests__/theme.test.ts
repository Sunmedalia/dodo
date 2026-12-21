import { describe, expect, it } from 'vitest'
import { DEFAULT_DODO_THEME, themeToCSSVars, themeToXterm } from '../theme/applyTheme'

describe('theme mapping', () => {
  it('maps Dodo theme palette to CSS variables and ANSI slots', () => {
    const vars = themeToCSSVars(DEFAULT_DODO_THEME)
    expect(vars['--bg']).toBe('#1e1f24')
    expect(vars['--accent']).toBe('#8dbeff')
    expect(vars['--ansi-0']).toBe('#191a20')
    expect(vars['--ansi-15']).toBe('#fdfeff')
  })

  it('maps Dodo theme palette to xterm.js theme object', () => {
    const xt = themeToXterm(DEFAULT_DODO_THEME)
    expect(xt.background).toBe(DEFAULT_DODO_THEME.background)
    expect(xt.foreground).toBe(DEFAULT_DODO_THEME.foreground)
    expect(xt.cursor).toBe(DEFAULT_DODO_THEME.accent)
    expect(xt.brightGreen).toBe(DEFAULT_DODO_THEME.ansi[10])
  })
})
