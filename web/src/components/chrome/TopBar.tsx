import React, { useEffect, useRef, useState } from 'react'
import {
  ChevronDown,
  Command,
  FolderOpen,
  GitBranch,
  Inbox,
  LayoutGrid,
  ListChecks,
  Maximize2,
  Minimize2,
  Palette,
  PanelLeft,
  Play,
  Plus,
  Settings,
  ShieldAlert,
  Terminal,
  X,
} from 'lucide-react'
import type { DensityMode } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

const LAYOUT_PRESETS = [
  { id: 'single', label: 'Single Pane' },
  { id: 'main-left', label: 'Main Left' },
  { id: 'even-h', label: 'Even Columns' },
  { id: 'even-v', label: 'Even Rows' },
  { id: 'grid', label: 'Grid' },
]

export const TopBar: React.FC = () => {
  const {
    projects,
    activeProjectId,
    snapshot,
    themes,
    activeTheme,
    density,
    sidebarOpen,
    zenMode,
    toggleSidebar,
    selectProject,
    openProjectPath,
    switchWorkspace,
    newTab,
    closeTab,
    applyLayoutPreset,
    setTheme,
    setPreviewTheme,
    setDensity,
    toggleZenMode,
    setPermissionDrawerOpen,
    setCommandPaletteOpen,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    toggleFloatingTerminal,
    togglePaneKind,
    toggleSyncInput,
    balanceLayout,
    saveSession,
    restoreSession,
    renameTab,
    openProjectFolderDialog,
    glassMaterial,
    setGlassMaterial,
    isDesktop,
    desktopPlatform,
  } = useWorkbenchStore()

  const [openMenu, setOpenMenu] = useState<null | 'projects' | 'layout' | 'theme'>(null)
  const [newProjPath, setNewProjPath] = useState('')
  const [editingTabId, setEditingTabId] = useState<number | null>(null)
  const [tabDraft, setTabDraft] = useState('')
  const menuRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setOpenMenu(null)
        setPreviewTheme(null)
      }
    }
    document.addEventListener('mousedown', onDocClick)
    return () => document.removeEventListener('mousedown', onDocClick)
  }, [setPreviewTheme])

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeProj = projects.find((p) => p.id === activeProjectId)
  const localPerms = snapshot?.permissions.length || 0
  const otherProjPerms = projects
    .filter((p) => p.id !== activeProjectId)
    .reduce((acc, p) => acc + (p.pendingPermissions || 0), 0)
  const totalPerms = localPerms + otherProjPerms

  const handleOpenProject = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newProjPath.trim()) return
    const ok = await openProjectPath(newProjPath.trim())
    if (ok) {
      setNewProjPath('')
      setOpenMenu(null)
    }
  }

  return (
    <header
      ref={menuRef}
      style={{
        height: 'var(--topbar-h)',
        borderBottom: '1px solid var(--glass-border)',
        paddingLeft: isDesktop && desktopPlatform === 'darwin' ? '78px' : '10px',
      }}
      className="dodo-glass-chrome dodo-drag-region flex items-center justify-between gap-2 pr-2.5 shrink-0 select-none relative z-30"
    >
      {/* Left: Sidebar toggle + Project switcher + Workspace tabs */}
      <div className="dodo-no-drag flex items-center gap-1.5 min-w-0 flex-1">
        {!zenMode && (
          <button
            type="button"
            onClick={toggleSidebar}
            title="Toggle Sidebar (Ctrl+B)"
            className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] transition-colors hover:bg-[var(--raised)]"
            style={{ color: sidebarOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <PanelLeft size={15} />
          </button>
        )}

        {/* Project switcher */}
        <div className="relative">
          <button
            type="button"
            onClick={() => setOpenMenu(openMenu === 'projects' ? null : 'projects')}
            className="h-7 px-2 flex items-center gap-1.5 rounded-[var(--radius-sm)] text-[var(--ui-fs-sm)] font-medium transition-colors hover:bg-[var(--raised)]"
            style={{ border: '1px solid color-mix(in srgb, var(--border) 70%, transparent)' }}
          >
            <span
              className="w-2 h-2 rounded-full shrink-0"
              style={{ background: otherProjPerms > 0 ? 'var(--warning)' : 'var(--accent)' }}
            />
            <span className="max-w-[140px] truncate">{activeProj?.name || 'dodo'}</span>
            {projects.length > 1 && (
              <span className="text-[10px] tabular-nums" style={{ color: 'var(--muted)' }}>
                ({projects.filter((p) => p.running).length})
              </span>
            )}
            <ChevronDown size={12} style={{ color: 'var(--muted)' }} />
          </button>

          {openMenu === 'projects' && (
            <div
              className="dodo-glass-sheet absolute left-0 top-full mt-2 w-80 p-2.5 z-50"
            >
              <div className="flex items-center justify-between px-2 pb-1.5">
                <span className="text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                  Projects
                </span>
                {isDesktop && (
                  <button
                    type="button"
                    onClick={() => {
                      setOpenMenu(null)
                      void openProjectFolderDialog()
                    }}
                    className="h-6 px-2 rounded-full text-[10.5px] font-medium flex items-center gap-1"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    <FolderOpen size={11} />
                    <span>Browse…</span>
                  </button>
                )}
              </div>
              <div className="max-h-56 overflow-y-auto flex flex-col gap-0.5">
                {projects.map((p) => {
                  const isActive = p.id === activeProjectId
                  return (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => {
                        void selectProject(p.id)
                        setOpenMenu(null)
                      }}
                      className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 transition-colors hover:bg-[var(--raised)]"
                      style={{
                        background: isActive ? 'var(--selection)' : undefined,
                      }}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span
                            className="w-1.5 h-1.5 rounded-full shrink-0"
                            style={{ background: p.running ? 'var(--success)' : 'var(--disabled)' }}
                          />
                          <span className="font-medium truncate text-[12px]">{p.name}</span>
                        </div>
                        <div className="text-[10.5px] truncate pl-3" style={{ color: 'var(--muted)' }}>
                          {p.root}
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        {p.pendingPermissions > 0 && (
                          <span
                            className="px-1.5 py-0.5 rounded text-[10px] font-semibold tabular-nums"
                            style={{ background: 'color-mix(in srgb, var(--warning) 20%, transparent)', color: 'var(--warning)' }}
                          >
                            ⚠ {p.pendingPermissions}
                          </span>
                        )}
                        {p.activeAgents > 0 && (
                          <span
                            className="px-1.5 py-0.5 rounded text-[10px] tabular-nums"
                            style={{ background: 'color-mix(in srgb, var(--accent) 18%, transparent)', color: 'var(--accent)' }}
                          >
                            {p.activeAgents}
                          </span>
                        )}
                      </div>
                    </button>
                  )
                })}
              </div>
              <form onSubmit={handleOpenProject} className="mt-2 pt-2 flex gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
                <div className="relative flex-1">
                  <FolderOpen size={12} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
                  <input
                    value={newProjPath}
                    onChange={(e) => setNewProjPath(e.target.value)}
                    placeholder="/path/to/repo"
                    className="w-full h-7 pl-6 pr-2 rounded-[var(--radius-sm)] text-[11.5px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </div>
                <button
                  type="submit"
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium shrink-0"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  Open
                </button>
              </form>
            </div>
          )}
        </div>

        {/* Workspace Tab strip */}
        {activeWS && (
          <div className="flex items-center gap-1 min-w-0 overflow-x-auto pl-1">
            {activeWS.tabs.map((tab) => (
              <div
                key={tab.id}
                onClick={() => void switchWorkspace(activeWS.id, tab.id)}
                className="group h-7 px-2.5 flex items-center gap-1.5 rounded-[var(--radius-sm)] text-[var(--ui-fs-sm)] cursor-pointer shrink-0 transition-colors"
                style={{
                  background: tab.active ? 'var(--raised)' : 'transparent',
                  color: tab.active ? 'var(--fg)' : 'var(--muted)',
                  border: tab.active ? '1px solid var(--border)' : '1px solid transparent',
                }}
              >
                {tab.permCount ? (
                  <span className="w-1.5 h-1.5 rounded-full dodo-pulse" style={{ background: 'var(--warning)' }} />
                ) : tab.runningCount ? (
                  <span className="w-1.5 h-1.5 rounded-full dodo-pulse" style={{ background: 'var(--success)' }} />
                ) : null}
                {editingTabId === tab.id ? (
                  <input
                    autoFocus
                    value={tabDraft}
                    onClick={(e) => e.stopPropagation()}
                    onChange={(e) => setTabDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        void renameTab(activeWS.ref, tab.ref, tabDraft)
                        setEditingTabId(null)
                      } else if (e.key === 'Escape') {
                        setEditingTabId(null)
                      }
                    }}
                    onBlur={() => {
                      if (tabDraft.trim() && tabDraft !== tab.title) void renameTab(activeWS.ref, tab.ref, tabDraft)
                      setEditingTabId(null)
                    }}
                    className="h-5 w-24 px-1 rounded text-[11px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
                  />
                ) : (
                  <span
                    onDoubleClick={(e) => {
                      e.stopPropagation()
                      setTabDraft(tab.title)
                      setEditingTabId(tab.id)
                    }}
                    title="Double-click to rename tab"
                    className="max-w-[140px] truncate"
                  >
                    {tab.index} {tab.title}
                  </span>
                )}
                {activeWS.tabs.length > 1 && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation()
                      void closeTab(activeWS.id, tab.id)
                    }}
                    className="opacity-0 group-hover:opacity-100 rounded p-0.5 hover:bg-[var(--selection)]"
                    title="Close Tab"
                  >
                    <X size={11} />
                  </button>
                )}
              </div>
            ))}
            <button
              type="button"
              onClick={() => void newTab('agent')}
              title="New Tab"
              className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)] shrink-0"
              style={{ color: 'var(--muted)' }}
            >
              <Plus size={14} />
            </button>
          </div>
        )}
      </div>

      {/* Right: Branch badge + Global Attention Pill + Layout + Theme/Density + Zen + Command Palette */}
      <div className="dodo-no-drag flex items-center gap-1.5 shrink-0">
        {activeWS?.branch && (
          <div
            className="hidden md:flex items-center gap-1 h-7 px-2 rounded-[var(--radius-sm)] text-[11px] font-mono-code"
            style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid color-mix(in srgb, var(--border) 60%, transparent)' }}
          >
            <GitBranch size={11} style={{ color: 'var(--accent)' }} />
            <span className="max-w-[120px] truncate">{activeWS.branch}</span>
            {activeWS.ahead ? <span style={{ color: 'var(--success)' }}>↑{activeWS.ahead}</span> : null}
            {activeWS.behind ? <span style={{ color: 'var(--warning)' }}>↓{activeWS.behind}</span> : null}
            {activeWS.dirtyFiles ? <span style={{ color: 'var(--info)' }}>Δ{activeWS.dirtyFiles}</span> : null}
          </div>
        )}

        {/* Global Attention Pill */}
        {totalPerms > 0 && (
          <button
            type="button"
            onClick={() => setPermissionDrawerOpen(true)}
            className="h-7 px-2.5 flex items-center gap-1.5 rounded-full text-[11px] font-semibold tabular-nums transition-transform hover:scale-[1.02]"
            style={{
              background: 'color-mix(in srgb, var(--warning) 20%, transparent)',
              color: 'var(--warning)',
              border: '1px solid color-mix(in srgb, var(--warning) 55%, transparent)',
            }}
          >
            <ShieldAlert size={13} className="dodo-pulse" />
            <span>{totalPerms} Approval{totalPerms > 1 ? 's' : ''}</span>
          </button>
        )}

        {/* Project Scripts */}
        <button
          type="button"
          onClick={() => setScriptsModalOpen(true)}
          title="Project Scripts (Alt+R)"
          className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <Play size={13} />
        </button>

        {/* Floating Terminal */}
        <button
          type="button"
          onClick={() => void toggleFloatingTerminal()}
          title="Floating Terminal (Alt+Space)"
          className="relative h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: activeWS?.floating?.visible ? 'var(--accent)' : 'var(--muted)' }}
        >
          <Terminal size={14} />
          {activeWS?.floating && !activeWS.floating.visible && (
            <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full" style={{ background: 'var(--success)' }} />
          )}
        </button>

        {/* Inbox */}
        <button
          type="button"
          onClick={() => void togglePaneKind('inbox')}
          title="Inbox (Alt+I)"
          className="relative h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <Inbox size={14} />
          {(snapshot?.unreadInbox || 0) > 0 && (
            <span
              className="absolute -top-0.5 -right-0.5 min-w-[14px] h-[14px] px-0.5 rounded-full text-[9px] font-bold flex items-center justify-center tabular-nums"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              {snapshot!.unreadInbox}
            </span>
          )}
        </button>

        {/* Tasks & Orchestration Drawer */}
        <button
          type="button"
          onClick={() => setTasksDrawerOpen(true)}
          title="Tasks & Orchestration (Alt+T)"
          className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <ListChecks size={14} />
        </button>

        {/* Settings */}
        <button
          type="button"
          onClick={() => void togglePaneKind('config')}
          title="Settings (Alt+,)"
          className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <Settings size={14} />
        </button>

        {/* Layout preset picker */}
        <div className="relative">
          <button
            type="button"
            onClick={() => setOpenMenu(openMenu === 'layout' ? null : 'layout')}
            title="Layout Presets"
            className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <LayoutGrid size={14} />
          </button>
          {openMenu === 'layout' && (
            <div className="dodo-glass-sheet absolute right-0 top-full mt-2 w-48 p-1.5 z-50">
              <div className="text-[10px] uppercase tracking-wider px-2 pb-1 font-semibold" style={{ color: 'var(--muted)' }}>
                Layout Presets
              </div>
              {LAYOUT_PRESETS.map((pr) => (
                <button
                  key={pr.id}
                  type="button"
                  onClick={() => {
                    void applyLayoutPreset(pr.id)
                    setOpenMenu(null)
                  }}
                  className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
                >
                  {pr.label}
                </button>
              ))}
              <div className="my-1" style={{ borderTop: '1px solid var(--border)' }} />
              <button
                type="button"
                onClick={() => { void balanceLayout(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Balance Ratios
              </button>
              <button
                type="button"
                onClick={() => { void toggleSyncInput(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
                style={{ color: activeWS?.tabs.find((t) => t.active)?.syncInput ? 'var(--warning)' : undefined }}
              >
                {activeWS?.tabs.find((t) => t.active)?.syncInput ? 'Disable Sync Input' : 'Enable Sync Input'}
              </button>
              <div className="my-1" style={{ borderTop: '1px solid var(--border)' }} />
              <button
                type="button"
                onClick={() => { void saveSession(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Save Session Snapshot
              </button>
              <button
                type="button"
                onClick={() => { void restoreSession(false); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Restore Session
              </button>
            </div>
          )}
        </div>

        {/* Theme & Density popover */}
        <div className="relative">
          <button
            type="button"
            onClick={() => {
              if (openMenu === 'theme') {
                setPreviewTheme(null)
                setOpenMenu(null)
              } else {
                setOpenMenu('theme')
              }
            }}
            title="Theme & Density"
            className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <Palette size={14} />
          </button>
          {openMenu === 'theme' && (
            <div
              onMouseLeave={() => setPreviewTheme(null)}
              className="dodo-glass-sheet absolute right-0 top-full mt-2 w-72 p-3 z-50"
            >
              <div className="text-[10px] uppercase tracking-wider px-1 pb-1.5 font-semibold" style={{ color: 'var(--muted)' }}>
                Glass Material
              </div>
              <div className="grid grid-cols-3 gap-1 mb-3">
                {(
                  [
                    { id: 'liquid-glass', label: 'Glass' },
                    { id: 'frosted', label: 'Frosted' },
                    { id: 'solid', label: 'Solid' },
                  ] as const
                ).map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => setGlassMaterial(m.id)}
                    className="h-7 rounded-full text-[11px] font-medium transition-colors"
                    style={{
                      background: glassMaterial === m.id ? 'var(--accent)' : 'var(--glass-pill)',
                      color: glassMaterial === m.id ? 'var(--on-accent)' : 'var(--fg)',
                    }}
                  >
                    {m.label}
                  </button>
                ))}
              </div>
              <div className="text-[10px] uppercase tracking-wider px-1 pb-1.5 font-semibold" style={{ color: 'var(--muted)' }}>
                Density
              </div>
              <div className="grid grid-cols-3 gap-1 mb-2.5">
                {(['compact', 'balanced', 'comfortable'] as DensityMode[]).map((d) => (
                  <button
                    key={d}
                    type="button"
                    onClick={() => setDensity(d)}
                    className="h-7 rounded-[var(--radius-sm)] text-[11px] capitalize font-medium transition-colors"
                    style={{
                      background: density === d ? 'var(--accent)' : 'var(--raised)',
                      color: density === d ? 'var(--on-accent)' : 'var(--fg)',
                    }}
                  >
                    {d}
                  </button>
                ))}
              </div>
              <div className="text-[10px] uppercase tracking-wider px-1 pb-1 font-semibold" style={{ color: 'var(--muted)' }}>
                Themes (hover to preview)
              </div>
              <div className="max-h-60 overflow-y-auto flex flex-col gap-0.5">
                {themes.map((t) => {
                  const isAct = t.name === activeTheme.name
                  return (
                    <button
                      key={t.name}
                      type="button"
                      onMouseEnter={() => setPreviewTheme(t)}
                      onClick={() => {
                        void setTheme(t.name)
                        setOpenMenu(null)
                      }}
                      className="w-full px-2 py-1.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 text-left text-[12px] hover:bg-[var(--raised)]"
                      style={{ background: isAct ? 'var(--selection)' : undefined }}
                    >
                      <span className="flex items-center gap-2 min-w-0">
                        <span
                          className="w-3.5 h-3.5 rounded-full shrink-0 border"
                          style={{
                            background: `linear-gradient(135deg, ${t.background} 50%, ${t.accent} 50%)`,
                            borderColor: t.border,
                          }}
                        />
                        <span className="truncate font-medium">{t.label}</span>
                      </span>
                      <span className="text-[10px]" style={{ color: isAct ? 'var(--accent)' : 'var(--muted)' }}>
                        {isAct ? 'active' : t.tone}
                      </span>
                    </button>
                  )
                })}
              </div>
            </div>
          )}
        </div>

        {/* Zen Mode */}
        <button
          type="button"
          onClick={toggleZenMode}
          title={zenMode ? 'Exit Zen Mode' : 'Zen Mode'}
          className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
          style={{ color: zenMode ? 'var(--accent)' : 'var(--muted)' }}
        >
          {zenMode ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
        </button>

        {/* Command Palette */}
        <button
          type="button"
          onClick={() => setCommandPaletteOpen(true)}
          className="h-7 px-2 flex items-center gap-1 rounded-[var(--radius-sm)] text-[11px] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)', border: '1px solid color-mix(in srgb, var(--border) 70%, transparent)' }}
        >
          <Command size={11} />
          <span>K</span>
        </button>
      </div>
    </header>
  )
}
