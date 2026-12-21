import React, { useState } from 'react'
import { ArrowUpRight, Columns2, EyeOff, Maximize2, Minimize2, RotateCw, Rows2, Sparkles, Terminal, X, FileDiff, FolderTree, Users, Inbox, Settings } from 'lucide-react'
import type { GUIPaneInfo } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export type DockZone = 'left' | 'right' | 'top' | 'bottom' | 'swap'

export interface PaneFrameProps {
  pane: GUIPaneInfo
  focused: boolean
  zoomed: boolean
  onFocus: () => void
  onDragStartPane: (uid: string) => void
  onDragEndPane: () => void
  isDragTarget: boolean
  onDockDrop: (zone: DockZone) => void
  children: React.ReactNode
}

function PaneIcon({ kind }: { kind: string }) {
  switch (kind) {
    case 'agent': return <Sparkles size={13} style={{ color: 'var(--accent)' }} />
    case 'terminal': return <Terminal size={13} style={{ color: 'var(--success)' }} />
    case 'diff': return <FileDiff size={13} style={{ color: 'var(--info)' }} />
    case 'files': return <FolderTree size={13} style={{ color: 'var(--muted)' }} />
    case 'group': return <Users size={13} style={{ color: 'var(--accent)' }} />
    case 'inbox': return <Inbox size={13} style={{ color: 'var(--warning)' }} />
    case 'config': return <Settings size={13} style={{ color: 'var(--muted)' }} />
    default: return <Terminal size={13} />
  }
}

export const PaneFrame: React.FC<PaneFrameProps> = ({
  pane,
  focused,
  zoomed,
  onFocus,
  onDragStartPane,
  onDragEndPane,
  isDragTarget,
  onDockDrop,
  children,
}) => {
  const { splitPane, zoomPane, hidePane, killPane, breakPane, respawnPane, renamePane } = useWorkbenchStore()
  const [hoverZone, setHoverZone] = useState<DockZone | null>(null)
  const [editingTitle, setEditingTitle] = useState(false)
  const [titleDraft, setTitleDraft] = useState(pane.title)

  const calcZone = (e: React.DragEvent<HTMLElement>): DockZone => {
    const rect = e.currentTarget.getBoundingClientRect()
    const rx = (e.clientX - rect.left) / Math.max(1, rect.width)
    const ry = (e.clientY - rect.top) / Math.max(1, rect.height)
    if (rx < 0.22) return 'left'
    if (rx > 0.78) return 'right'
    if (ry < 0.22) return 'top'
    if (ry > 0.78) return 'bottom'
    return 'swap'
  }

  const stateColor =
    pane.blocked || pane.state === 'permission' || pane.state === 'blocked'
      ? 'var(--warning)'
      : pane.running || pane.state === 'running'
        ? 'var(--success)'
        : pane.state === 'error'
          ? 'var(--danger)'
          : null

  return (
    <section
      data-testid={`pane-${pane.kind}`}
      onMouseDown={onFocus}
      onDragOver={(e) => {
        if (!isDragTarget) return
        e.preventDefault()
        setHoverZone(calcZone(e))
      }}
      onDragLeave={() => setHoverZone(null)}
      onDrop={(e) => {
        if (!isDragTarget) return
        e.preventDefault()
        const zone = calcZone(e)
        setHoverZone(null)
        onDockDrop(zone)
      }}
      className={`group/pane relative flex flex-col w-full h-full min-w-0 min-h-0 overflow-hidden dodo-glass-pane ${focused ? 'dodo-glass-pane-focused' : ''}`}
    >
      {/* Pane Header (draggable to dock/swap) */}
      <div
        draggable={!zoomed}
        onDragStart={(e) => {
          e.dataTransfer.setData('text/plain', pane.uid)
          e.dataTransfer.effectAllowed = 'move'
          onDragStartPane(pane.uid)
        }}
        onDragEnd={() => {
          setHoverZone(null)
          onDragEndPane()
        }}
        style={{
          height: 'var(--pane-header-h)',
        }}
        className="dodo-glass-pane-header flex items-center justify-between gap-2 px-3 shrink-0 select-none cursor-grab active:cursor-grabbing"
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <PaneIcon kind={pane.kind} />
          {editingTitle ? (
            <input
              autoFocus
              value={titleDraft}
              onChange={(e) => setTitleDraft(e.target.value)}
              onClick={(e) => e.stopPropagation()}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void renamePane(pane.uid, titleDraft)
                  setEditingTitle(false)
                } else if (e.key === 'Escape') {
                  setEditingTitle(false)
                }
              }}
              onBlur={() => {
                if (titleDraft.trim() && titleDraft !== pane.title) void renamePane(pane.uid, titleDraft)
                setEditingTitle(false)
              }}
              className="h-5 px-1 rounded text-[11px] outline-none w-32"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
            />
          ) : (
            <span
              onDoubleClick={(e) => {
                e.stopPropagation()
                setTitleDraft(pane.title)
                setEditingTitle(true)
              }}
              title="Double-click to rename pane"
              className="font-medium text-[var(--ui-fs-sm)] truncate cursor-text"
              style={{ color: focused ? 'var(--fg)' : 'var(--muted)' }}
            >
              {pane.title}
            </span>
          )}
          {pane.externalAgent && (
            <span
              className="px-1.5 py-0.2 rounded text-[9.5px] font-mono-code"
              style={{ background: 'color-mix(in srgb, var(--info) 18%, transparent)', color: 'var(--info)' }}
            >
              {pane.externalAgent}
            </span>
          )}
          {stateColor && (
            <span
              className="inline-flex items-center gap-1 px-1.5 rounded text-[9.5px] uppercase font-semibold"
              style={{ background: `color-mix(in srgb, ${stateColor} 18%, transparent)`, color: stateColor }}
            >
              <span className="w-1.5 h-1.5 rounded-full dodo-pulse" style={{ background: stateColor }} />
              {pane.blocked ? 'approval' : pane.state}
            </span>
          )}
          {pane.cwd && (
            <span className="hidden lg:inline text-[10.5px] font-mono-code truncate max-w-[180px]" style={{ color: 'var(--disabled)' }}>
              {pane.cwd.split('/').slice(-2).join('/')}
            </span>
          )}
        </div>

        <div
          className={`flex items-center gap-0.5 shrink-0 transition-opacity duration-150 ${
            focused ? 'opacity-90' : 'opacity-40 group-hover/pane:opacity-95'
          }`}
        >
          <button
            type="button"
            title="Split Right"
            onClick={(e) => { e.stopPropagation(); void splitPane('horizontal', 'terminal', { target: pane.uid }) }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <Columns2 size={12} />
          </button>
          <button
            type="button"
            title="Split Down"
            onClick={(e) => { e.stopPropagation(); void splitPane('vertical', 'terminal', { target: pane.uid }) }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <Rows2 size={12} />
          </button>
          <button
            type="button"
            title="Break to New Tab"
            onClick={(e) => { e.stopPropagation(); void breakPane(pane.uid) }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <ArrowUpRight size={12} />
          </button>
          {pane.kind === 'terminal' && (
            <button
              type="button"
              title="Respawn Shell"
              onClick={(e) => {
                e.stopPropagation()
                if (!window.confirm(`Respawn shell in "${pane.title}"?`)) return
                void respawnPane(pane.uid)
              }}
              className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
              style={{ color: 'var(--muted)' }}
            >
              <RotateCw size={11} />
            </button>
          )}
          <button
            type="button"
            title={zoomed ? 'Unzoom (Alt+Z)' : 'Zoom (Alt+Z)'}
            onClick={(e) => { e.stopPropagation(); void zoomPane(pane.uid) }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: zoomed ? 'var(--accent)' : 'var(--muted)' }}
          >
            {zoomed ? <Minimize2 size={12} /> : <Maximize2 size={12} />}
          </button>
          <button
            type="button"
            title="Hide Pane (keep alive)"
            onClick={(e) => { e.stopPropagation(); void hidePane(pane.uid) }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <EyeOff size={12} />
          </button>
          <button
            type="button"
            title="Close Pane"
            onClick={(e) => {
              e.stopPropagation()
              if (pane.running && !window.confirm(`Pane "${pane.title}" is running. Close it?`)) return
              void killPane(pane.uid)
            }}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <X size={12} />
          </button>
        </div>
      </div>

      {/* Pane body */}
      <div className="flex-1 min-w-0 min-h-0 overflow-hidden relative">
        {children}
      </div>

      {/* 5-zone frosted glass drag dock preview overlay */}
      {isDragTarget && hoverZone && (
        <div
          className="pointer-events-none absolute z-30 rounded-[12px] border-2 transition-all duration-150"
          style={{
            background: 'color-mix(in srgb, var(--accent) 20%, transparent)',
            backdropFilter: 'blur(12px)',
            WebkitBackdropFilter: 'blur(12px)',
            borderColor: 'color-mix(in srgb, var(--accent) 80%, transparent)',
            boxShadow: 'inset 0 1px 0 rgba(255,255,255,0.22)',
            ...(hoverZone === 'left'
              ? { top: 6, bottom: 6, left: 6, width: '48%' }
              : hoverZone === 'right'
                ? { top: 6, bottom: 6, right: 6, width: '48%' }
                : hoverZone === 'top'
                  ? { top: 6, left: 6, right: 6, height: '48%' }
                  : hoverZone === 'bottom'
                    ? { bottom: 6, left: 6, right: 6, height: '48%' }
                    : { inset: 10 }),
          }}
        >
          <div className="w-full h-full flex items-center justify-center text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--fg)' }}>
            {hoverZone === 'swap' ? 'Swap' : `Dock ${hoverZone}`}
          </div>
        </div>
      )}
    </section>
  )
}
