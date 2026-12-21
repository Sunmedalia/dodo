import React, { useMemo, useRef, useState } from 'react'
import {
  Bot,
  ChevronDown,
  ChevronRight,
  Columns2,
  FolderGit2,
  GitBranch,
  MessageSquare,
  Plus,
  Rows2,
  ShieldAlert,
  Sparkles,
  Terminal,
  Trash2,
  Users,
} from 'lucide-react'
import type { GUIPaneInfo, SidebarMode } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

function statePriority(p: GUIPaneInfo): number {
  if (p.blocked || p.state === 'permission' || p.state === 'blocked' || (p.pendingPermissions || 0) > 0) return 0
  if (p.running || p.state === 'running') return 1
  if (p.state === 'error') return 2
  if (p.state === 'done' || p.state === 'completed') return 3
  return 4
}

function stateDotColor(p: GUIPaneInfo): string {
  if (p.blocked || p.state === 'permission' || p.state === 'blocked' || (p.pendingPermissions || 0) > 0) return 'var(--warning)'
  if (p.running || p.state === 'running') return 'var(--success)'
  if (p.state === 'error') return 'var(--danger)'
  if (p.state === 'done' || p.state === 'completed') return 'var(--info)'
  return 'var(--disabled)'
}

export const Sidebar: React.FC = () => {
  const {
    snapshot,
    sidebarOpen,
    sidebarWidth,
    sidebarMode,
    zenMode,
    groupList,
    setSidebarMode,
    setSidebarWidth,
    setNewWorkspaceModalOpen,
    setNewGroupModalOpen,
    refreshGroups,
    togglePaneKind,
    openGroupInPane,
    setTasksDrawerOpen,
    switchWorkspace,
    killWorkspace,
    renameWorkspace,
    splitPane,
    approvePermission,
  } = useWorkbenchStore()

  const [expandedWS, setExpandedWS] = useState<Record<number, boolean>>({})
  const [showArchivedGroups, setShowArchivedGroups] = useState(false)
  const [editingWSId, setEditingWSId] = useState<number | null>(null)
  const [wsDraft, setWsDraft] = useState('')
  const draggingRef = useRef(false)

  const allAgents = useMemo(() => {
    if (!snapshot) return []
    const items: Array<{ pane: GUIPaneInfo; wsTitle: string; tabTitle: string; branch?: string }> = []
    for (const ws of snapshot.workspaces) {
      for (const tab of ws.tabs) {
        for (const p of tab.panes) {
          if (p.kind === 'agent' || p.agentName || p.externalAgent) {
            items.push({ pane: p, wsTitle: ws.title, tabTitle: tab.title, branch: ws.branch })
          }
        }
      }
    }
    items.sort((a, b) => statePriority(a.pane) - statePriority(b.pane))
    return items
  }, [snapshot])

  const attentionCount = snapshot?.permissions.length || 0
  const groups = useMemo(() => {
    const raw =
      groupList.length > 0
        ? groupList.map((g) => ({
            id: g.id,
            name: g.name,
            topic: g.topic,
            mode: g.policy?.dispatchMode || 'parallel',
            memberCount: g.memberCount || 0,
            archived: g.archived,
          }))
        : snapshot?.groups || []
    return showArchivedGroups ? raw : raw.filter((g) => !g.archived)
  }, [groupList, snapshot?.groups, showArchivedGroups])

  if (zenMode || !sidebarOpen) return null

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    draggingRef.current = true
    const startX = e.clientX
    const startW = sidebarWidth
    const onMove = (mv: PointerEvent) => {
      if (!draggingRef.current) return
      setSidebarWidth(startW + (mv.clientX - startX))
    }
    const onUp = () => {
      draggingRef.current = false
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
  }

  return (
    <aside
      style={{
        width: sidebarWidth,
        background: 'var(--chrome)',
        borderRight: '1px solid var(--border)',
      }}
      className="relative flex flex-col shrink-0 h-full select-none"
    >
      {/* 3-view segmented switcher */}
      <div className="p-2 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
        <div
          className="grid grid-cols-3 gap-0.5 p-0.5 rounded-[var(--radius-sm)]"
          style={{ background: 'var(--bg)' }}
        >
          {(
            [
              { id: 'spaces', label: 'Spaces', icon: FolderGit2 },
              { id: 'agents', label: 'Agents', icon: Bot, badge: attentionCount || allAgents.length, alert: attentionCount > 0 },
              { id: 'groups', label: 'Groups', icon: Users, badge: snapshot?.groups.filter((g) => !g.archived).length || 0 },
            ] as Array<{ id: SidebarMode; label: string; icon: React.ComponentType<{ size?: number }>; badge?: number; alert?: boolean }>
          ).map((tab) => {
            const active = sidebarMode === tab.id
            const Icon = tab.icon
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => {
                  setSidebarMode(tab.id)
                  if (tab.id === 'groups') void refreshGroups()
                }}
                className="h-7 rounded-[4px] flex items-center justify-center gap-1 text-[11px] font-medium transition-colors"
                style={{
                  background: active ? 'var(--raised)' : 'transparent',
                  color: active ? 'var(--fg)' : 'var(--muted)',
                }}
              >
                <Icon size={12} />
                <span>{tab.label}</span>
                {tab.badge ? (
                  <span
                    className="px-1 rounded text-[9.5px] font-semibold tabular-nums"
                    style={{
                      background: tab.alert ? 'color-mix(in srgb, var(--warning) 25%, transparent)' : 'color-mix(in srgb, var(--accent) 18%, transparent)',
                      color: tab.alert ? 'var(--warning)' : 'var(--muted)',
                    }}
                  >
                    {tab.badge}
                  </span>
                ) : null}
              </button>
            )
          })}
        </div>
      </div>

      {/* Scrollable View Body */}
      <div className="flex-1 overflow-y-auto p-1.5 flex flex-col gap-1">
        {sidebarMode === 'spaces' && (
          <>
            {(snapshot?.workspaces || []).map((ws) => {
              const isExp = expandedWS[ws.id] ?? ws.active
              const wsPorts = (snapshot?.ports || []).filter((pt) => pt.workspaceId === ws.id)
              return (
                <div
                  key={ws.id}
                  className="rounded-[var(--radius-sm)] overflow-hidden"
                  style={{
                    background: ws.active ? 'color-mix(in srgb, var(--raised) 65%, transparent)' : 'transparent',
                    border: ws.active ? '1px solid color-mix(in srgb, var(--border) 85%, transparent)' : '1px solid transparent',
                  }}
                >
                  <div
                    onClick={() => void switchWorkspace(ws.id)}
                    className="group flex items-center gap-1.5 px-1.5 cursor-pointer hover:bg-[var(--raised)]"
                    style={{ height: 'var(--row-h)' }}
                  >
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        setExpandedWS((prev) => ({ ...prev, [ws.id]: !isExp }))
                      }}
                      className="p-0.5 rounded hover:bg-[var(--selection)]"
                      style={{ color: 'var(--muted)' }}
                    >
                      {isExp ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                    </button>
                    {editingWSId === ws.id ? (
                      <input
                        autoFocus
                        value={wsDraft}
                        onClick={(e) => e.stopPropagation()}
                        onChange={(e) => setWsDraft(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            void renameWorkspace(ws.ref, wsDraft)
                            setEditingWSId(null)
                          } else if (e.key === 'Escape') {
                            setEditingWSId(null)
                          }
                        }}
                        onBlur={() => {
                          if (wsDraft.trim() && wsDraft !== ws.title) void renameWorkspace(ws.ref, wsDraft)
                          setEditingWSId(null)
                        }}
                        className="h-5 flex-1 min-w-0 px-1 rounded text-[11px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
                      />
                    ) : (
                      <span
                        onDoubleClick={(e) => {
                          e.stopPropagation()
                          setWsDraft(ws.title)
                          setEditingWSId(ws.id)
                        }}
                        title="Double-click to rename workspace"
                        className="font-medium truncate flex-1 text-[var(--ui-fs)]"
                      >
                        {ws.title}
                      </span>
                    )}
                    {ws.permCount ? (
                      <span className="text-[10px] font-semibold tabular-nums" style={{ color: 'var(--warning)' }}>
                        ⚠{ws.permCount}
                      </span>
                    ) : ws.dirtyFiles ? (
                      <span className="text-[10px] tabular-nums font-mono-code" style={{ color: 'var(--info)' }}>
                        Δ{ws.dirtyFiles}
                      </span>
                    ) : ws.runningCount ? (
                      <span className="w-2 h-2 rounded-full dodo-pulse" style={{ background: 'var(--success)' }} />
                    ) : null}
                    {(snapshot?.workspaces.length || 0) > 1 && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          if (window.confirm(`Close workspace "${ws.title}"?`)) {
                            void killWorkspace(ws.ref)
                          }
                        }}
                        className="opacity-0 group-hover:opacity-100 p-0.5 rounded hover:bg-[var(--selection)]"
                        style={{ color: 'var(--danger)' }}
                        title="Close Workspace"
                      >
                        <Trash2 size={11} />
                      </button>
                    )}
                  </div>

                  {/* Branch + listening ports meta strip */}
                  {(ws.branch || wsPorts.length > 0 || ws.isWorktree) && (
                    <div className="flex flex-wrap items-center gap-1 px-6 pb-1 text-[10px] font-mono-code" style={{ color: 'var(--muted)' }}>
                      {ws.branch && (
                        <span className="inline-flex items-center gap-0.5 truncate max-w-[140px]">
                          <GitBranch size={9.5} style={{ color: 'var(--accent)' }} />
                          {ws.branch}
                        </span>
                      )}
                      {ws.isWorktree && (
                        <span
                          className="px-1 rounded text-[9px]"
                          style={{ background: 'color-mix(in srgb, var(--accent) 18%, transparent)', color: 'var(--accent)' }}
                        >
                          wt
                        </span>
                      )}
                      {wsPorts.map((pt) => (
                        <a
                          key={`${pt.paneId}-${pt.port}`}
                          href={pt.url || `http://127.0.0.1:${pt.port}`}
                          target="_blank"
                          rel="noreferrer"
                          onClick={(e) => e.stopPropagation()}
                          className="px-1 rounded hover:underline"
                          style={{ background: 'color-mix(in srgb, var(--success) 16%, transparent)', color: 'var(--success)' }}
                        >
                          :{pt.port}
                        </a>
                      ))}
                    </div>
                  )}

                  {/* Nested panes */}
                  {isExp && (
                    <div className="pl-5 pr-1 pb-1.5 flex flex-col gap-0.5">
                      {ws.tabs.flatMap((tab) =>
                        tab.panes.map((p) => (
                          <button
                            key={p.uid}
                            type="button"
                            onClick={() => void switchWorkspace(ws.id, tab.id, p.id)}
                            className="w-full px-2 py-1 rounded-[4px] flex items-center gap-1.5 text-left text-[var(--ui-fs-sm)] hover:bg-[var(--raised)]"
                            style={{
                              color: p.active && tab.active && ws.active ? 'var(--fg)' : 'var(--muted)',
                              background: p.active && tab.active && ws.active ? 'var(--selection)' : undefined,
                              opacity: p.hidden ? 0.6 : 1,
                            }}
                          >
                            <span
                              className={`w-1.5 h-1.5 rounded-full shrink-0 ${p.running ? 'dodo-pulse' : ''}`}
                              style={{ background: stateDotColor(p) }}
                            />
                            {p.kind === 'agent' ? <Sparkles size={11} /> : p.kind === 'terminal' ? <Terminal size={11} /> : <MessageSquare size={11} />}
                            <span className="truncate flex-1">{p.title}</span>
                            {p.hidden && <span className="text-[9px] uppercase">hid</span>}
                          </button>
                        )),
                      )}
                    </div>
                  )}
                </div>
              )
            })}

            <button
              type="button"
              onClick={() => setNewWorkspaceModalOpen(true)}
              className="mt-1 h-8 px-2.5 rounded-[var(--radius-sm)] flex items-center gap-1.5 text-[12px] font-medium transition-colors hover:bg-[var(--raised)]"
              style={{ color: 'var(--accent)', border: '1px dashed color-mix(in srgb, var(--accent) 45%, transparent)' }}
            >
              <Plus size={13} />
              <span>New Workspace</span>
            </button>
          </>
        )}

        {sidebarMode === 'agents' && (
          <div className="flex flex-col gap-1.5">
            {allAgents.length === 0 ? (
              <div className="p-3 text-[12px]" style={{ color: 'var(--muted)' }}>
                No active agents yet. Launch one from the Agent panel or bottom dock.
              </div>
            ) : (
              allAgents.map(({ pane, wsTitle, branch }) => {
                const isBlocked = pane.blocked || (pane.pendingPermissions || 0) > 0 || pane.state === 'permission'
                const pendingPerm = snapshot?.permissions.find((pr) => pr.paneUid === pane.uid)
                return (
                  <div
                    key={pane.uid}
                    onClick={() => void switchWorkspace(pane.workspaceId, pane.tabId, pane.id)}
                    className="p-2 rounded-[var(--radius-sm)] cursor-pointer transition-colors hover:bg-[var(--raised)]"
                    style={{
                      background: isBlocked ? 'color-mix(in srgb, var(--warning) 10%, var(--surface))' : 'var(--surface)',
                      border: `1px solid ${isBlocked ? 'color-mix(in srgb, var(--warning) 50%, transparent)' : 'var(--border)'}`,
                    }}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="flex items-center gap-1.5 min-w-0">
                        <span
                          className={`w-2 h-2 rounded-full shrink-0 ${pane.running || isBlocked ? 'dodo-pulse' : ''}`}
                          style={{ background: stateDotColor(pane) }}
                        />
                        <span className="font-semibold text-[12px] truncate">{pane.agentName || pane.title}</span>
                      </div>
                      <span className="text-[10px] uppercase tracking-wide shrink-0" style={{ color: isBlocked ? 'var(--warning)' : 'var(--muted)' }}>
                        {isBlocked ? 'Approval' : pane.state}
                      </span>
                    </div>
                    <div className="mt-1 text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>
                      {wsTitle}{branch ? ` · ${branch}` : ''}{pane.tool ? ` · ${pane.tool}` : ''}
                    </div>
                    {isBlocked && pendingPerm && (
                      <div className="mt-1.5 pt-1.5 flex flex-col gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
                        <div className="flex items-center gap-1 text-[10.5px] truncate" style={{ color: 'var(--warning)' }}>
                          <ShieldAlert size={11} />
                          <span className="truncate">{pendingPerm.title}</span>
                        </div>
                        {pendingPerm.source === 'native' && (
                          <div className="flex gap-1">
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation()
                                void approvePermission(pane.uid, pendingPerm.id, 'allow')
                              }}
                              className="flex-1 h-6 rounded text-[10.5px] font-semibold"
                              style={{ background: 'var(--success)', color: '#101412' }}
                            >
                              Allow
                            </button>
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation()
                                void approvePermission(pane.uid, pendingPerm.id, 'deny')
                              }}
                              className="flex-1 h-6 rounded text-[10.5px] font-semibold"
                              style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
                            >
                              Deny
                            </button>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                )
              })
            )}
          </div>
        )}

        {sidebarMode === 'groups' && (
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between px-1 pb-0.5 text-[10.5px]" style={{ color: 'var(--muted)' }}>
              <span>Agent Rooms</span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => setShowArchivedGroups((v) => !v)}
                  className="hover:underline"
                >
                  {showArchivedGroups ? 'Hide arch' : 'Archived'}
                </button>
                <button
                  type="button"
                  onClick={() => setNewGroupModalOpen(true)}
                  className="inline-flex items-center gap-0.5 font-medium"
                  style={{ color: 'var(--accent)' }}
                >
                  <Plus size={11} />
                  <span>New</span>
                </button>
              </div>
            </div>
            {groups.length === 0 ? (
              <div className="p-2.5 rounded-[var(--radius-sm)] text-[11.5px] flex flex-col gap-2" style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}>
                <span>No groups yet. Create a room for parallel or /council multi-agent review.</span>
                <button
                  type="button"
                  onClick={() => setNewGroupModalOpen(true)}
                  className="h-7 rounded text-[11px] font-semibold"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  + New Group
                </button>
              </div>
            ) : (
              groups.map((g) => (
                <div
                  key={g.id}
                  onClick={() => void openGroupInPane(g.id)}
                  className="p-2 rounded-[var(--radius-sm)] cursor-pointer hover:bg-[var(--raised)]"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)', opacity: g.archived ? 0.65 : 1 }}
                >
                  <div className="flex items-center justify-between gap-1">
                    <span className="font-medium text-[12px] truncate">#{g.name}</span>
                    <span
                      className="px-1.5 py-0.5 rounded text-[9.5px] uppercase"
                      style={{ background: 'var(--raised)', color: 'var(--accent)' }}
                    >
                      {g.mode || 'parallel'}
                    </span>
                  </div>
                  {g.topic && (
                    <div className="mt-0.5 text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>
                      {g.topic}
                    </div>
                  )}
                  <div className="mt-1 text-[10px]" style={{ color: 'var(--muted)' }}>
                    {g.memberCount} member{g.memberCount === 1 ? '' : 's'}
                    {g.archived ? ' · archived' : ''}
                  </div>
                </div>
              ))
            )}
          </div>
        )}
      </div>

      {/* Bottom Dock */}
      <div className="p-2 shrink-0 flex flex-col gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
        <div className="grid grid-cols-2 gap-1">
          <button
            type="button"
            onClick={() => void splitPane('horizontal', 'terminal')}
            className="h-7 px-2 rounded-[var(--radius-sm)] flex items-center justify-center gap-1 text-[11px] font-medium hover:bg-[var(--selection)]"
            style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            title="Split Terminal Right (Alt+V)"
          >
            <Columns2 size={12} />
            <span>Split Term</span>
          </button>
          <button
            type="button"
            onClick={() => void splitPane('vertical', 'agent')}
            className="h-7 px-2 rounded-[var(--radius-sm)] flex items-center justify-center gap-1 text-[11px] font-medium hover:bg-[var(--selection)]"
            style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            title="Split Agent Down (Alt+S)"
          >
            <Rows2 size={12} />
            <span>Split Agent</span>
          </button>
        </div>
        <div className="grid grid-cols-3 gap-1 text-[10px]" style={{ color: 'var(--muted)' }}>
          <button
            type="button"
            onClick={() => void togglePaneKind('diff')}
            title="Toggle Diff Review (Alt+D)"
            className="h-6 rounded hover:bg-[var(--raised)]"
          >
            Diff
          </button>
          <button
            type="button"
            onClick={() => void togglePaneKind('files')}
            title="Toggle Files Preview (Alt+F)"
            className="h-6 rounded hover:bg-[var(--raised)]"
          >
            Files
          </button>
          <button
            type="button"
            onClick={() => void togglePaneKind('group')}
            title="Toggle Agent Group (Alt+G)"
            className="h-6 rounded hover:bg-[var(--raised)]"
          >
            Groups
          </button>
          <button
            type="button"
            onClick={() => void togglePaneKind('inbox')}
            title="Toggle Inbox (Alt+I)"
            className="h-6 rounded hover:bg-[var(--raised)] flex items-center justify-center gap-1"
          >
            <span>Inbox</span>
            {(snapshot?.unreadInbox || 0) > 0 && (
              <span
                className="px-1 rounded text-[9px] font-semibold tabular-nums"
                style={{ background: 'color-mix(in srgb, var(--accent) 22%, transparent)', color: 'var(--accent)' }}
              >
                {snapshot!.unreadInbox}
              </span>
            )}
          </button>
          <button
            type="button"
            onClick={() => setTasksDrawerOpen(true)}
            title="Tasks & Orchestration (Alt+T)"
            className="h-6 rounded hover:bg-[var(--raised)]"
          >
            Tasks
          </button>
          <button
            type="button"
            onClick={() => void togglePaneKind('config')}
            title="Settings (Alt+,)"
            className="h-6 rounded hover:bg-[var(--raised)]"
          >
            Settings
          </button>
        </div>
      </div>

      {/* Drag resize handle */}
      <div
        onPointerDown={startResize}
        className="absolute top-0 right-0 w-1.5 h-full cursor-col-resize hover:bg-[var(--accent)] opacity-0 hover:opacity-50 transition-opacity"
      />
    </aside>
  )
}
