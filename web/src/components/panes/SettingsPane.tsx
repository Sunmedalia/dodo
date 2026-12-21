import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  CheckCircle2,
  Download,
  KeyRound,
  Palette,
  Plug,
  Plus,
  RefreshCw,
  Shield,
  Sparkles,
  Trash2,
  Wrench,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import type {
  DensityMode,
  ExternalHarnessStatusDTO,
  GUIHookActionResponse,
  GUIHookTestResult,
  GUIProviderActionResponse,
  GUIRemoteModelDTO,
  GUISettingsSnapshotResponse,
} from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

type SettingsSection = 'providers' | 'themes' | 'hooks' | 'safety'

export const SettingsPane: React.FC<{ pane?: unknown }> = () => {
  const {
    activeProjectId,
    themes,
    activeTheme,
    density,
    settingsRevision,
    setTheme,
    setPreviewTheme,
    setDensity,
    toast,
  } = useWorkbenchStore()

  const [section, setSection] = useState<SettingsSection>('providers')
  const [snap, setSnap] = useState<GUISettingsSnapshotResponse | null>(null)
  const [loading, setLoading] = useState(false)

  // Provider forms
  const [addProviderOpen, setAddProviderOpen] = useState(false)
  const [pId, setPId] = useState('')
  const [pKind, setPKind] = useState('openai-chat')
  const [pBaseURL, setPBaseURL] = useState('')
  const [pEnv, setPEnv] = useState('')
  const [pKey, setPKey] = useState('')
  const [pInsecure, setPInsecure] = useState(false)
  const [keyDrafts, setKeyDrafts] = useState<Record<string, string>>({})
  const [remoteModels, setRemoteModels] = useState<Record<string, GUIRemoteModelDTO[]>>({})
  const [modelDrafts, setModelDrafts] = useState<Record<string, string>>({})

  // Themes filter
  const [themeTone, setThemeTone] = useState<'all' | 'dark' | 'light'>('all')
  const [themeQuery, setThemeQuery] = useState('')

  // Hooks state
  const [hookScope, setHookScope] = useState<'user' | 'project'>('user')
  const [harnesses, setHarnesses] = useState<ExternalHarnessStatusDTO[]>([])
  const [hookTestResult, setHookTestResult] = useState<GUIHookTestResult | null>(null)

  const loadSettings = useCallback(async (scope: 'user' | 'project' = hookScope) => {
    if (!activeProjectId) return
    setLoading(true)
    try {
      const res = await callRPC<GUISettingsSnapshotResponse>(activeProjectId, 'gui.settings.snapshot', { scope })
      setSnap(res)
      setHarnesses(res.harnesses || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load settings', 'danger')
    } finally {
      setLoading(false)
    }
  }, [activeProjectId, hookScope, toast])

  useEffect(() => {
    void loadSettings(hookScope)
  }, [loadSettings, hookScope, settingsRevision])

  const saveSettings = async (patch: Record<string, unknown>, okMsg = 'Saved settings') => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUISettingsSnapshotResponse>(activeProjectId, 'gui.settings.save', patch)
      setSnap(res)
      toast(okMsg, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Save failed', 'danger')
    }
  }

  const providerAction = async (payload: Record<string, unknown>) => {
    if (!activeProjectId) return null
    try {
      const res = await callRPC<GUIProviderActionResponse>(activeProjectId, 'gui.provider.action', payload)
      if (res.settings) setSnap(res.settings)
      if (res.message) toast(res.message, 'success')
      return res
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Provider action failed', 'danger')
      return null
    }
  }

  const hookAction = async (op: string, agentId?: string) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIHookActionResponse>(activeProjectId, 'gui.hook.action', {
        op,
        scope: hookScope,
        agentId: agentId || undefined,
      })
      setHarnesses(res.harnesses || [])
      if (res.testResult) setHookTestResult(res.testResult)
      if (res.message) toast(res.message, res.testResult && !res.testResult.ok ? 'warning' : 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Hook action failed', 'danger')
    }
  }

  const handleCreateProvider = async (e: React.FormEvent) => {
    e.preventDefault()
    const res = await providerAction({
      op: 'upsert_provider',
      providerId: pId.trim(),
      kind: pKind,
      baseUrl: pBaseURL.trim(),
      apiKeyEnv: pEnv.trim(),
      apiKey: pKey.trim(),
      allowInsecureHttp: pInsecure,
    })
    if (res?.ok) {
      setPId('')
      setPBaseURL('')
      setPEnv('')
      setPKey('')
      setPInsecure(false)
      setAddProviderOpen(false)
    }
  }

  const filteredThemes = useMemo(() => {
    const q = themeQuery.trim().toLowerCase()
    return themes.filter((t) => {
      if (themeTone === 'dark' && t.isLight) return false
      if (themeTone === 'light' && !t.isLight) return false
      if (!q) return true
      return t.label.toLowerCase().includes(q) || t.name.toLowerCase().includes(q)
    })
  }, [themes, themeTone, themeQuery])

  const navItems: Array<{ id: SettingsSection; label: string; icon: React.ComponentType<{ size?: number }> }> = [
    { id: 'providers', label: 'Providers & Models', icon: KeyRound },
    { id: 'themes', label: 'Themes & Density', icon: Palette },
    { id: 'hooks', label: 'External Hooks', icon: Plug },
    { id: 'safety', label: 'Safety & Web', icon: Shield },
  ]

  return (
    <div className="w-full h-full flex min-h-0" style={{ background: 'var(--bg)', color: 'var(--fg)' }} data-testid="pane-settings">
      {/* Left Category Rail */}
      <nav
        className="w-44 shrink-0 p-2 flex flex-col gap-0.5"
        style={{ background: 'var(--chrome)', borderRight: '1px solid var(--border)' }}
      >
        <div className="px-2 py-1 text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
          Settings
        </div>
        {navItems.map((it) => {
          const Icon = it.icon
          const active = section === it.id
          return (
            <button
              key={it.id}
              type="button"
              onClick={() => setSection(it.id)}
              className="h-8 px-2 rounded-[var(--radius-sm)] flex items-center gap-2 text-[12px] font-medium text-left transition-colors"
              style={{
                background: active ? 'var(--selection)' : 'transparent',
                color: active ? 'var(--accent)' : 'var(--fg)',
              }}
            >
              <Icon size={13} />
              <span className="truncate">{it.label}</span>
            </button>
          )
        })}
        <button
          type="button"
          onClick={() => void loadSettings(hookScope)}
          className="mt-auto h-7 px-2 rounded-[var(--radius-sm)] flex items-center justify-center gap-1 text-[11px] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <RefreshCw size={11} className={loading ? 'animate-spin' : ''} />
          <span>Refresh</span>
        </button>
      </nav>

      {/* Main Content */}
      <div className="flex-1 min-w-0 overflow-y-auto p-4 flex flex-col gap-4">
        {section === 'providers' && (
          <>
            <div className="flex items-center justify-between gap-2">
              <div>
                <h2 className="text-[15px] font-semibold">Providers & Models</h2>
                <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                  Active default: <span className="font-mono-code" style={{ color: 'var(--accent)' }}>{snap?.defaultProvider || '(unset)'} / {snap?.defaultModel || '(unset)'}</span>
                </p>
              </div>
              <button
                type="button"
                onClick={() => setAddProviderOpen((v) => !v)}
                className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                <Plus size={12} />
                <span>Add Provider</span>
              </button>
            </div>

            {addProviderOpen && (
              <form
                onSubmit={(e) => void handleCreateProvider(e)}
                className="p-3 rounded-[var(--radius)] flex flex-col gap-2"
                style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
              >
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={pId}
                    onChange={(e) => setPId(e.target.value)}
                    placeholder="Provider ID (e.g. openai)"
                    className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <select
                    value={pKind}
                    onChange={(e) => setPKind(e.target.value)}
                    className="h-7 px-2 rounded text-[12px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="openai-chat">openai-chat</option>
                    <option value="openai-responses">openai-responses</option>
                    <option value="anthropic">anthropic</option>
                    <option value="gemini">gemini</option>
                  </select>
                </div>
                <input
                  value={pBaseURL}
                  onChange={(e) => setPBaseURL(e.target.value)}
                  placeholder="Base URL (https://api.openai.com/v1)"
                  className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={pEnv}
                    onChange={(e) => setPEnv(e.target.value)}
                    placeholder="API Key Env (optional)"
                    className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <input
                    type="password"
                    value={pKey}
                    onChange={(e) => setPKey(e.target.value)}
                    placeholder="API Key (stored in 0600 secrets)"
                    className="h-7 px-2 rounded text-[12px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </div>
                <label className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--muted)' }}>
                  <input type="checkbox" checked={pInsecure} onChange={(e) => setPInsecure(e.target.checked)} />
                  Allow insecure HTTP (LAN)
                </label>
                <div className="flex justify-end gap-1.5">
                  <button type="button" onClick={() => setAddProviderOpen(false)} className="h-7 px-2.5 rounded text-[11px]" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                    Cancel
                  </button>
                  <button type="submit" className="h-7 px-3 rounded text-[11px] font-medium" style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}>
                    Save Provider
                  </button>
                </div>
              </form>
            )}

            <div className="flex flex-col gap-3">
              {(snap?.providers || []).length === 0 ? (
                <div className="p-4 rounded-[var(--radius)] text-[12px]" style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}>
                  No LLM providers configured yet. Click Add Provider to configure Anthropic, OpenAI, Gemini, or a local endpoint.
                </div>
              ) : (
                (snap?.providers || []).map((prov) => (
                  <div
                    key={prov.id}
                    className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5"
                    style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                  >
                    <div className="flex items-center justify-between gap-2 flex-wrap">
                      <div className="flex items-center gap-2 min-w-0">
                        <span className="font-semibold text-[13px]">{prov.name || prov.id}</span>
                        <span className="px-1.5 py-0.5 rounded text-[10px] font-mono-code" style={{ background: 'var(--raised)', color: 'var(--accent)' }}>
                          {prov.kind}
                        </span>
                        <span
                          className="px-1.5 py-0.5 rounded text-[10px] font-semibold"
                          style={{
                            background: prov.hasApiKey
                              ? 'color-mix(in srgb, var(--success) 18%, transparent)'
                              : prov.isLocal
                                ? 'color-mix(in srgb, var(--info) 18%, transparent)'
                                : 'color-mix(in srgb, var(--warning) 18%, transparent)',
                            color: prov.hasApiKey ? 'var(--success)' : prov.isLocal ? 'var(--info)' : 'var(--warning)',
                          }}
                        >
                          {prov.hasApiKey ? `Key Set (${prov.apiKeySource || 'secrets'})` : prov.isLocal ? 'Local' : 'No Key'}
                        </span>
                      </div>
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          onClick={async () => {
                            const res = await providerAction({ op: 'fetch_models', providerId: prov.id })
                            if (res?.remoteModels) setRemoteModels((prev) => ({ ...prev, [prov.id]: res.remoteModels }))
                          }}
                          className="h-6 px-2 rounded text-[10.5px] flex items-center gap-1 hover:bg-[var(--selection)]"
                          style={{ background: 'var(--raised)', color: 'var(--fg)' }}
                        >
                          <Download size={10} />
                          <span>Fetch Models</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => void providerAction({ op: 'delete_provider', providerId: prov.id })}
                          className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
                          style={{ color: 'var(--danger)' }}
                          title="Delete provider"
                        >
                          <Trash2 size={12} />
                        </button>
                      </div>
                    </div>
                    <div className="text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {prov.baseUrl}
                    </div>

                    {/* API Key setter (write-only, never displays saved value) */}
                    <div className="flex items-center gap-1.5">
                      <input
                        type="password"
                        value={keyDrafts[prov.id] || ''}
                        onChange={(e) => setKeyDrafts((prev) => ({ ...prev, [prov.id]: e.target.value }))}
                        placeholder="Set / replace API key (write-only)"
                        className="h-7 flex-1 px-2 rounded text-[11.5px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <button
                        type="button"
                        onClick={async () => {
                          const val = (keyDrafts[prov.id] || '').trim()
                          if (!val) return
                          await providerAction({ op: 'set_api_key', providerId: prov.id, apiKey: val })
                          setKeyDrafts((prev) => ({ ...prev, [prov.id]: '' }))
                        }}
                        className="h-7 px-2.5 rounded text-[11px] font-medium"
                        style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        Save Key
                      </button>
                      {prov.hasApiKey && (
                        <button
                          type="button"
                          onClick={() => void providerAction({ op: 'set_api_key', providerId: prov.id, clearApiKey: true })}
                          className="h-7 px-2 rounded text-[11px]"
                          style={{ background: 'var(--raised)', color: 'var(--danger)' }}
                        >
                          Clear
                        </button>
                      )}
                    </div>

                    {/* Models list */}
                    <div className="flex flex-wrap gap-1.5">
                      {(prov.models || []).map((m) => {
                        const isDef = snap?.defaultProvider === prov.id && snap?.defaultModel === m.id
                        return (
                          <div
                            key={m.id}
                            className="flex items-center gap-1 px-2 py-1 rounded-[var(--radius-sm)] text-[11px] font-mono-code"
                            style={{
                              background: isDef ? 'var(--selection)' : 'var(--bg)',
                              border: `1px solid ${isDef ? 'var(--accent)' : 'var(--border)'}`,
                            }}
                          >
                            <button
                              type="button"
                              onClick={() => void providerAction({ op: 'set_default_model', providerId: prov.id, modelId: m.id })}
                              className="hover:underline"
                              title="Set as default model"
                            >
                              {isDef ? '★ ' : ''}
                              {m.id}
                            </button>
                            <button
                              type="button"
                              onClick={() => void providerAction({ op: 'delete_model', providerId: prov.id, modelId: m.id })}
                              style={{ color: 'var(--muted)' }}
                              title="Remove model"
                            >
                              ×
                            </button>
                          </div>
                        )
                      })}
                    </div>

                    {/* Add manual model */}
                    <div className="flex items-center gap-1.5">
                      <input
                        value={modelDrafts[prov.id] || ''}
                        onChange={(e) => setModelDrafts((prev) => ({ ...prev, [prov.id]: e.target.value }))}
                        placeholder="Add model ID..."
                        className="h-6 flex-1 px-2 rounded text-[11px] font-mono-code outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <button
                        type="button"
                        onClick={async () => {
                          const mid = (modelDrafts[prov.id] || '').trim()
                          if (!mid) return
                          await providerAction({ op: 'upsert_model', providerId: prov.id, modelId: mid })
                          setModelDrafts((prev) => ({ ...prev, [prov.id]: '' }))
                        }}
                        className="h-6 px-2 rounded text-[10.5px]"
                        style={{ background: 'var(--raised)', color: 'var(--fg)' }}
                      >
                        + Add Model
                      </button>
                    </div>

                    {/* Fetched remote models */}
                    {(remoteModels[prov.id] || []).length > 0 && (
                      <div className="pt-1 flex flex-wrap gap-1">
                        {(remoteModels[prov.id] || []).slice(0, 20).map((rm) => (
                          <button
                            key={rm.id}
                            type="button"
                            onClick={() =>
                              void providerAction({
                                op: 'upsert_model',
                                providerId: prov.id,
                                modelId: rm.id,
                                modelName: rm.displayName,
                                contextWindow: rm.contextWindow,
                                maxOutputTokens: rm.maxOutputTokens,
                              })
                            }
                            className="px-1.5 py-0.5 rounded text-[10px] font-mono-code hover:underline"
                            style={{ background: 'color-mix(in srgb, var(--accent) 14%, transparent)', color: 'var(--accent)' }}
                          >
                            + {rm.id}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          </>
        )}

        {section === 'themes' && (
          <>
            <div>
              <h2 className="text-[15px] font-semibold">Themes & Density</h2>
              <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                Hover a theme card to live-preview; click to save to config.
              </p>
            </div>
            <div className="flex items-center gap-2 flex-wrap">
              <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                {(['compact', 'balanced', 'comfortable'] as DensityMode[]).map((d) => (
                  <button
                    key={d}
                    type="button"
                    onClick={() => setDensity(d)}
                    className="h-7 px-3 rounded text-[11.5px] capitalize font-medium"
                    style={{
                      background: density === d ? 'var(--accent)' : 'transparent',
                      color: density === d ? 'var(--on-accent)' : 'var(--fg)',
                    }}
                  >
                    {d}
                  </button>
                ))}
              </div>
              <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                {(['all', 'dark', 'light'] as const).map((tone) => (
                  <button
                    key={tone}
                    type="button"
                    onClick={() => setThemeTone(tone)}
                    className="h-7 px-2.5 rounded text-[11.5px] capitalize"
                    style={{
                      background: themeTone === tone ? 'var(--raised)' : 'transparent',
                      color: themeTone === tone ? 'var(--fg)' : 'var(--muted)',
                    }}
                  >
                    {tone}
                  </button>
                ))}
              </div>
              <input
                value={themeQuery}
                onChange={(e) => setThemeQuery(e.target.value)}
                placeholder="Filter themes..."
                className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            </div>

            <div
              onMouseLeave={() => setPreviewTheme(null)}
              className="grid grid-cols-2 md:grid-cols-3 gap-2.5"
            >
              {filteredThemes.map((t) => {
                const isActive = t.name.toLowerCase() === activeTheme.name.toLowerCase()
                return (
                  <button
                    key={t.name}
                    type="button"
                    onMouseEnter={() => setPreviewTheme(t)}
                    onClick={() => void setTheme(t.name)}
                    className="p-2.5 rounded-[var(--radius)] text-left flex flex-col gap-2 transition-transform hover:scale-[1.01]"
                    style={{
                      background: t.surface,
                      color: t.foreground,
                      border: `2px solid ${isActive ? t.accent : t.border}`,
                    }}
                  >
                    <div className="flex items-center justify-between gap-1">
                      <span className="text-[12px] font-semibold truncate">{t.label}</span>
                      {isActive && <Sparkles size={12} style={{ color: t.accent }} />}
                    </div>
                    <div className="flex items-center gap-1">
                      {[t.background, t.accent, t.success, t.warning, t.danger].map((c, idx) => (
                        <span key={idx} className="h-3.5 flex-1 rounded-sm" style={{ background: c }} />
                      ))}
                    </div>
                  </button>
                )
              })}
            </div>
          </>
        )}

        {section === 'hooks' && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="text-[15px] font-semibold">External CLI Hooks</h2>
                <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                  Bridge Claude, Codex, Gemini, Cursor, OpenCode, Pi, and AGY lifecycle events into Dodo.
                </p>
              </div>
              <div className="flex items-center gap-1.5">
                <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                  {(['user', 'project'] as const).map((sc) => (
                    <button
                      key={sc}
                      type="button"
                      onClick={() => setHookScope(sc)}
                      className="h-7 px-2.5 rounded text-[11px] capitalize font-medium"
                      style={{
                        background: hookScope === sc ? 'var(--accent)' : 'transparent',
                        color: hookScope === sc ? 'var(--on-accent)' : 'var(--fg)',
                      }}
                    >
                      {sc}
                    </button>
                  ))}
                </div>
                <button
                  type="button"
                  onClick={() => void hookAction('install_all')}
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Install All
                </button>
                <button
                  type="button"
                  onClick={() => void hookAction('repair_all')}
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1"
                  style={{ background: 'var(--raised)', color: 'var(--warning)', border: '1px solid var(--border)' }}
                >
                  <Wrench size={11} />
                  <span>Repair All</span>
                </button>
              </div>
            </div>

            {hookTestResult && (
              <div
                className="p-3 rounded-[var(--radius)] text-[11.5px] flex flex-col gap-1"
                style={{
                  background: 'var(--surface)',
                  border: `1px solid ${hookTestResult.ok ? 'var(--success)' : 'var(--warning)'}`,
                }}
              >
                <div className="font-semibold flex items-center gap-1.5">
                  <CheckCircle2 size={13} style={{ color: hookTestResult.ok ? 'var(--success)' : 'var(--warning)' }} />
                  <span>
                    Test {hookTestResult.agentId}: {hookTestResult.summary}
                  </span>
                </div>
                <div className="font-mono-code text-[10.5px]" style={{ color: 'var(--muted)' }}>
                  Binary: {hookTestResult.binary || '(none)'} ({hookTestResult.binaryFound ? 'found' : 'missing'}) · Events: {(hookTestResult.events || []).length}
                </div>
                {(hookTestResult.issues || []).length > 0 && (
                  <div style={{ color: 'var(--warning)' }}>Issues: {(hookTestResult.issues || []).join('; ')}</div>
                )}
              </div>
            )}

            <div className="flex flex-col gap-2">
              {harnesses.map((h) => (
                <div
                  key={h.id}
                  className="p-3 rounded-[var(--radius)] flex items-center justify-between gap-3"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-[12.5px]">{h.name}</span>
                      <span
                        className="px-1.5 py-0.5 rounded text-[10px] font-semibold"
                        style={{
                          background: h.hooked
                            ? h.needsRepair
                              ? 'color-mix(in srgb, var(--warning) 20%, transparent)'
                              : 'color-mix(in srgb, var(--success) 18%, transparent)'
                            : 'var(--raised)',
                          color: h.hooked ? (h.needsRepair ? 'var(--warning)' : 'var(--success)') : 'var(--muted)',
                        }}
                      >
                        {h.hooked ? (h.needsRepair ? 'Needs Repair' : 'Hooked') : h.detected ? 'Detected' : 'Not Found'}
                      </span>
                    </div>
                    <div className="mt-0.5 text-[10.5px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {h.settingsPath || h.binaryPath || h.note || ''}
                    </div>
                    {(h.hookIssues || []).length > 0 && (
                      <div className="mt-0.5 text-[10.5px]" style={{ color: 'var(--warning)' }}>
                        {(h.hookIssues || [])[0]}
                      </div>
                    )}
                  </div>
                  {h.supportsHook && (
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => void hookAction('test', h.id)}
                        className="h-7 px-2 rounded text-[11px] hover:bg-[var(--selection)]"
                        style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        Test
                      </button>
                      {h.hooked && !h.needsRepair ? (
                        <button
                          type="button"
                          onClick={() => void hookAction('uninstall', h.id)}
                          className="h-7 px-2 rounded text-[11px]"
                          style={{ background: 'var(--raised)', color: 'var(--danger)' }}
                        >
                          Uninstall
                        </button>
                      ) : (
                        <button
                          type="button"
                          onClick={() => void hookAction(h.needsRepair ? 'repair' : 'install', h.id)}
                          className="h-7 px-2.5 rounded text-[11px] font-medium"
                          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                        >
                          {h.needsRepair ? 'Repair' : 'Install'}
                        </button>
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </>
        )}

        {section === 'safety' && snap && (
          <>
            <div>
              <h2 className="text-[15px] font-semibold">Safety & Native Web Tools</h2>
              <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                Config file: <span className="font-mono-code">{snap.configPath}</span>
              </p>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                <div className="text-[12px] font-semibold">Workspace & Agent Safety</div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Trust Current Folder</span>
                  <input
                    type="checkbox"
                    checked={snap.folderTrusted}
                    onChange={(e) => void saveSettings({ trustCurrentFolder: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Default Agent Mode</span>
                  <select
                    value={snap.defaultMode}
                    onChange={(e) => void saveSettings({ defaultMode: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="auto">auto</option>
                    <option value="plan">plan</option>
                    <option value="ask">ask</option>
                    <option value="bypass">bypass</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Sensitive File Policy</span>
                  <select
                    value={snap.sensitiveFilePolicy}
                    onChange={(e) => void saveSettings({ sensitiveFilePolicy: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="confirm">confirm</option>
                    <option value="block">block</option>
                    <option value="allow">allow</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Auto-Verify</span>
                  <select
                    value={snap.autoVerify}
                    onChange={(e) => void saveSettings({ autoVerify: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="on_failure">on_failure</option>
                    <option value="always">always</option>
                    <option value="off">off</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Require Command Permission</span>
                  <input
                    type="checkbox"
                    checked={snap.requireCommandPermission}
                    onChange={(e) => void saveSettings({ requireCommandPermission: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Sandbox Commands</span>
                  <input
                    type="checkbox"
                    checked={snap.sandboxCommands}
                    onChange={(e) => void saveSettings({ sandboxCommands: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Auto-Compact</span>
                  <input
                    type="checkbox"
                    checked={snap.autoCompact}
                    onChange={(e) => void saveSettings({ autoCompact: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Enable Repo Map</span>
                  <input
                    type="checkbox"
                    checked={snap.enableRepoMap}
                    onChange={(e) => void saveSettings({ enableRepoMap: e.target.checked })}
                  />
                </label>
              </div>

              <div className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                <div className="text-[12px] font-semibold">Native Web Tools</div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Web Tools Enabled</span>
                  <input
                    type="checkbox"
                    checked={snap.web.enabled}
                    onChange={(e) => void saveSettings({ webEnabled: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Require Web Permission</span>
                  <input
                    type="checkbox"
                    checked={snap.web.requirePermission}
                    onChange={(e) => void saveSettings({ webRequirePermission: e.target.checked })}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Max Results (0–10)</span>
                  <input
                    type="number"
                    min={0}
                    max={10}
                    value={snap.web.maxResults || 0}
                    onChange={(e) => void saveSettings({ webMaxResults: Number(e.target.value) })}
                    className="h-7 w-20 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Timeout (s)</span>
                  <input
                    type="number"
                    min={0}
                    max={120}
                    value={snap.web.timeoutSeconds || 0}
                    onChange={(e) => void saveSettings({ webTimeoutSeconds: Number(e.target.value) })}
                    className="h-7 w-20 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
                <div className="text-[12px] font-semibold pt-2" style={{ borderTop: '1px solid var(--border)' }}>
                  Terminal & UI
                </div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Thinking Display</span>
                  <select
                    value={snap.thinkingDisplay}
                    onChange={(e) => void saveSettings({ thinkingDisplay: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="stream_collapse">stream_collapse</option>
                    <option value="collapsed">collapsed</option>
                    <option value="expanded">expanded</option>
                    <option value="hidden">hidden</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Desktop Notifications</span>
                  <select
                    value={snap.desktopNotifications}
                    onChange={(e) => void saveSettings({ desktopNotifications: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="auto">auto</option>
                    <option value="always">always</option>
                    <option value="off">off</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Terminal Scrollback</span>
                  <input
                    type="number"
                    min={500}
                    max={100000}
                    step={500}
                    value={snap.terminalScrollback}
                    onBlur={(e) => void saveSettings({ terminalScrollback: Number(e.target.value) })}
                    onChange={(e) => setSnap((prev) => (prev ? { ...prev, terminalScrollback: Number(e.target.value) } : prev))}
                    className="h-7 w-24 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
