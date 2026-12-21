import React, { useState } from 'react'
import { Eye, Lock, Unlock } from 'lucide-react'
import { openExternalURL } from '../../api/desktop'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const StatusBar: React.FC = () => {
  const {
    connectionStatus,
    health,
    snapshot,
    activeTheme,
    density,
    glassMaterial,
    passthroughLock,
    togglePassthroughLock,
    toggleSyncInput,
    showPane,
  } = useWorkbenchStore()

  const [hiddenOpen, setHiddenOpen] = useState(false)

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeTab = activeWS?.tabs.find((t) => t.active) || activeWS?.tabs[0]
  const hiddenPanes = activeTab?.panes.filter((p) => p.hidden) || []

  let runningAgents = 0
  let waitingAgents = snapshot?.permissions.length || 0
  for (const ws of snapshot?.workspaces || []) {
    runningAgents += ws.runningCount || 0
  }

  const connColor =
    connectionStatus === 'connected'
      ? 'var(--success)'
      : connectionStatus === 'reconnecting'
        ? 'var(--warning)'
        : 'var(--danger)'

  return (
    <footer
      style={{
        height: 'var(--statusbar-h)',
        borderTop: '1px solid var(--glass-border)',
        color: 'var(--muted)',
      }}
      className="dodo-glass-chrome flex items-center justify-between gap-3 px-3.5 text-[11px] shrink-0 select-none relative z-20"
    >
      <div className="flex items-center gap-3 min-w-0">
        <span className="inline-flex items-center gap-1.5 shrink-0">
          <span className="w-2 h-2 rounded-full" style={{ background: connColor }} />
          <span className="capitalize">{connectionStatus === 'connected' ? 'Live' : connectionStatus}</span>
          {health?.version && <span className="font-mono-code opacity-75">v{health.version}</span>}
        </span>

        {snapshot?.root && (
          <span className="font-mono-code truncate max-w-[260px] hidden sm:inline opacity-85">
            {snapshot.root}
          </span>
        )}

        <span className="tabular-nums shrink-0">
          {runningAgents} running{waitingAgents > 0 ? ` · ${waitingAgents} waiting` : ''}
        </span>
      </div>

      <div className="flex items-center gap-2.5 shrink-0">
        {/* Listening ports quick links */}
        {(snapshot?.ports || []).slice(0, 3).map((pt) => (
          <button
            key={`${pt.paneId}-${pt.port}`}
            type="button"
            onClick={() => openExternalURL(pt.url || `http://127.0.0.1:${pt.port}`)}
            className="font-mono-code px-2 py-0.5 rounded-full hover:brightness-110 transition"
            style={{ background: 'color-mix(in srgb, var(--success) 16%, transparent)', color: 'var(--success)', border: '1px solid color-mix(in srgb, var(--success) 30%, transparent)' }}
          >
            :{pt.port}
          </button>
        ))}

        {/* Restore Hidden panes */}
        {hiddenPanes.length > 0 && (
          <div className="relative">
            <button
              type="button"
              onClick={() => setHiddenOpen((v) => !v)}
              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--raised)]"
              style={{ color: 'var(--accent)' }}
            >
              <Eye size={11} />
              <span>Restore ({hiddenPanes.length})</span>
            </button>
            {hiddenOpen && (
              <div
                className="absolute right-0 bottom-full mb-1 w-48 rounded-[var(--radius-sm)] shadow-2xl p-1 z-50"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                {hiddenPanes.map((p) => (
                  <button
                    key={p.uid}
                    type="button"
                    onClick={() => {
                      void showPane(p.uid)
                      setHiddenOpen(false)
                    }}
                    className="w-full text-left px-2 py-1 rounded text-[11px] hover:bg-[var(--raised)]"
                    style={{ color: 'var(--fg)' }}
                  >
                    {p.title} ({p.kind})
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        <button
          type="button"
          onClick={() => void toggleSyncInput()}
          title="Toggle Sync Input across visible terminals in this tab"
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--raised)]"
          style={{
            background: activeTab?.syncInput ? 'color-mix(in srgb, var(--warning) 20%, transparent)' : undefined,
            color: activeTab?.syncInput ? 'var(--warning)' : 'var(--muted)',
            fontWeight: activeTab?.syncInput ? 700 : 400,
          }}
        >
          <span>{activeTab?.syncInput ? 'SYNC INPUT' : 'Sync'}</span>
        </button>

        <button
          type="button"
          onClick={togglePassthroughLock}
          title="Toggle Terminal Passthrough Lock"
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--raised)]"
          style={{ color: passthroughLock ? 'var(--warning)' : 'var(--muted)' }}
        >
          {passthroughLock ? <Lock size={11} /> : <Unlock size={11} />}
          <span className="hidden md:inline">{passthroughLock ? 'PTY Locked' : 'Shortcuts'}</span>
        </button>

        <span className="hidden sm:inline opacity-75">
          {activeTheme.label} · {density} · {glassMaterial === 'liquid-glass' ? 'Glass' : glassMaterial === 'frosted' ? 'Frosted' : 'Solid'}
        </span>
      </div>
    </footer>
  )
}
