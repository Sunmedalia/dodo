import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { SettingsPane } from '../components/panes/SettingsPane'
import { useWorkbenchStore } from '../stores/workbenchStore'
import { DEFAULT_DODO_THEME } from '../theme/applyTheme'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

const baseSnapshot = {
  configPath: '/tmp/config.jsonc',
  projectRoot: '/tmp/repo',
  folderTrusted: true,
  defaultAgent: 'dodo',
  shell: '/bin/zsh',
  terminalScrollback: 10000,
  desktopNotifications: 'auto',
  defaultProvider: 'openai',
  defaultModel: 'gpt-4o',
  defaultMode: 'auto',
  reasoningEffort: 'medium',
  thinkingDisplay: 'stream_collapse',
  autoVerify: 'on_failure',
  autoCompact: true,
  compactionThreshold: 0.8,
  enableRepoMap: true,
  sandboxCommands: false,
  sensitiveFilePolicy: 'confirm',
  requireCommandPermission: false,
  permissionTimeoutSec: 600,
  web: {
    enabled: true,
    requirePermission: false,
    timeoutSeconds: 30,
    maxResults: 5,
  },
  providers: [
    {
      id: 'openai',
      kind: 'openai-chat',
      name: 'OpenAI',
      baseUrl: 'https://api.openai.com/v1',
      hasApiKey: true,
      apiKeySource: 'secrets',
      models: [{ id: 'gpt-4o', name: 'GPT-4o' }],
    },
  ],
  harnesses: [
    {
      id: 'claude',
      name: 'Claude Code',
      detected: true,
      supportsHook: true,
      hooked: false,
      hookEvents: [],
      hookIssues: [],
      settingsPath: '/tmp/.claude/settings.json',
    },
  ],
}

describe('SettingsPane', () => {
  const setTheme = vi.fn().mockResolvedValue(undefined)
  const setPreviewTheme = vi.fn()

  beforeEach(() => {
    mockCallRPC.mockReset()
    setTheme.mockClear()
    setPreviewTheme.mockClear()
    mockCallRPC.mockImplementation(async (_proj: string, action: string, payload?: unknown) => {
      if (action === 'gui.settings.snapshot') return baseSnapshot
      if (action === 'gui.settings.save') {
        return { ...baseSnapshot, ...(payload as object) }
      }
      if (action === 'gui.hook.action') {
        const p = payload as { op?: string }
        return {
          ok: true,
          scope: 'user',
          harnesses: baseSnapshot.harnesses,
          testResult:
            p.op === 'test'
              ? {
                  agentId: 'claude',
                  ok: false,
                  installed: false,
                  needsRepair: false,
                  binary: 'claude',
                  binaryFound: true,
                  events: [],
                  missingEvents: ['Stop'],
                  issues: [],
                  summary: 'Hook is not installed yet',
                }
              : undefined,
        }
      }
      return { ok: true, settings: baseSnapshot, remoteModels: [] }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      themes: [DEFAULT_DODO_THEME],
      activeTheme: DEFAULT_DODO_THEME,
      density: 'balanced',
      settingsRevision: 0,
      setTheme,
      setPreviewTheme,
      setDensity: vi.fn(),
      toast: vi.fn(),
    })
  })

  it('renders providers without secrets, switches to Themes/Hooks/Safety', async () => {
    render(<SettingsPane />)

    await waitFor(() => expect(screen.getByText('OpenAI')).toBeInTheDocument())
    expect(screen.getByText(/Key Set/)).toBeInTheDocument()

    // Themes gallery
    fireEvent.click(screen.getByRole('button', { name: /themes & density/i }))
    fireEvent.click(screen.getByText(DEFAULT_DODO_THEME.label))
    expect(setTheme).toHaveBeenCalledWith(DEFAULT_DODO_THEME.name)

    // External Hooks matrix
    fireEvent.click(screen.getByRole('button', { name: /external hooks/i }))
    expect(screen.getByText('Claude Code')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^test$/i }))
    await waitFor(() => expect(screen.getByText(/Hook is not installed yet/)).toBeInTheDocument())

    // Safety & Web
    fireEvent.click(screen.getByRole('button', { name: /safety & web/i }))
    const trustCheckbox = screen.getByLabelText(/trust current folder/i)
    fireEvent.click(trustCheckbox)
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'gui.settings.save', { trustCurrentFolder: false })
    })
  })
})
