import { setDesktopAppearance, setDesktopMaterial } from '../api/desktop'
import type { DensityMode, GlassMaterial, GUIThemeDTO } from '../api/types'

export const DEFAULT_DODO_THEME: GUIThemeDTO = {
  name: 'dodo',
  label: 'dodo',
  description: 'Dark · slate & sky blue',
  tone: 'dark',
  isLight: false,
  background: '#1e1f24',
  foreground: '#f6f8ff',
  surface: '#23252c',
  raised: '#2b2e37',
  chromeBg: '#23252c',
  muted: '#c5cddf',
  disabled: '#a9b3c7',
  accent: '#8dbeff',
  onAccent: '#101318',
  border: '#424653',
  borderFocus: '#8dbeff',
  selection: '#35445d',
  success: '#94dbb3',
  warning: '#f2e09c',
  danger: '#ff96a8',
  info: '#86d9e2',
  diffAddBg: '#20332f',
  diffAddFg: '#a3e5ba',
  diffDelBg: '#38262f',
  diffDelFg: '#ffa0b0',
  ansi: [
    '#191a20', '#ee8094', '#84cda0', '#e3d38b',
    '#83b4f5', '#c4a1f2', '#76cacd', '#e1e6f2',
    '#b8c2d7', '#ff96a8', '#a3e5ba', '#f2e09c',
    '#9bc9ff', '#d5b9ff', '#94e4e9', '#fdfeff',
  ],
}

export function themeToCSSVars(theme: GUIThemeDTO): Record<string, string> {
  const vars: Record<string, string> = {
    '--bg': theme.background,
    '--surface': theme.surface,
    '--raised': theme.raised,
    '--chrome': theme.chromeBg,
    '--fg': theme.foreground,
    '--muted': theme.muted,
    '--disabled': theme.disabled,
    '--accent': theme.accent,
    '--on-accent': theme.onAccent,
    '--border': theme.border,
    '--border-focus': theme.borderFocus || theme.accent,
    '--selection': theme.selection,
    '--success': theme.success,
    '--warning': theme.warning,
    '--danger': theme.danger,
    '--info': theme.info,
    '--diff-add-bg': theme.diffAddBg,
    '--diff-add-fg': theme.diffAddFg,
    '--diff-del-bg': theme.diffDelBg,
    '--diff-del-fg': theme.diffDelFg,
  }
  theme.ansi.forEach((c, i) => {
    vars[`--ansi-${i}`] = c
  })
  return vars
}

export function applyTheme(theme: GUIThemeDTO): void {
  const root = document.documentElement
  const vars = themeToCSSVars(theme)
  for (const [k, v] of Object.entries(vars)) {
    root.style.setProperty(k, v)
  }
  root.style.colorScheme = theme.isLight ? 'light' : 'dark'
  root.setAttribute('data-tone', theme.isLight ? 'light' : 'dark')
  setDesktopAppearance(theme.isLight)
}

export function applyDensity(density: DensityMode): void {
  document.documentElement.setAttribute('data-density', density)
  try {
    localStorage.setItem('dodo-gui-density', density)
  } catch {
    // ignore storage errors
  }
}

export function loadSavedDensity(): DensityMode {
  try {
    const raw = localStorage.getItem('dodo-gui-density')
    if (raw === 'compact' || raw === 'balanced' || raw === 'comfortable') {
      return raw
    }
  } catch {
    // ignore
  }
  return 'balanced'
}

export function applyMaterial(material: GlassMaterial): void {
  document.documentElement.setAttribute('data-material', material)
  setDesktopMaterial(material)
  try {
    localStorage.setItem('dodo-gui-material', material)
  } catch {
    // ignore storage errors
  }
}

export function loadSavedMaterial(isDesktop = false): GlassMaterial {
  try {
    const raw = localStorage.getItem('dodo-gui-material')
    if (raw === 'liquid-glass' || raw === 'frosted' || raw === 'solid') {
      return raw
    }
  } catch {
    // ignore
  }
  return isDesktop ? 'liquid-glass' : 'liquid-glass'
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace('#', '').trim()
  if (clean.length !== 6) return hex
  const r = parseInt(clean.slice(0, 2), 16)
  const g = parseInt(clean.slice(2, 4), 16)
  const b = parseInt(clean.slice(4, 6), 16)
  return `rgba(${r}, ${g}, ${b}, ${alpha})`
}

export function themeToXterm(theme: GUIThemeDTO, material: GlassMaterial = 'solid') {
  const a = theme.ansi
  const alpha = material === 'liquid-glass' ? 0.0 : material === 'frosted' ? 0.35 : 1.0
  return {
    background: alpha === 0 ? 'rgba(0,0,0,0)' : alpha < 1 ? hexToRgba(theme.background, alpha) : theme.background,
    foreground: theme.foreground,
    cursor: theme.accent,
    cursorAccent: theme.background,
    selectionBackground: theme.selection,
    black: a[0],
    red: a[1],
    green: a[2],
    yellow: a[3],
    blue: a[4],
    magenta: a[5],
    cyan: a[6],
    white: a[7],
    brightBlack: a[8],
    brightRed: a[9],
    brightGreen: a[10],
    brightYellow: a[11],
    brightBlue: a[12],
    brightMagenta: a[13],
    brightCyan: a[14],
    brightWhite: a[15],
  }
}
