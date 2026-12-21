import React, { useEffect, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  AlertTriangle,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  History,
  ImagePlus,
  Loader2,
  RotateCcw,
  Search,
  Send,
  ShieldAlert,
  Sparkles,
  Square,
  Terminal,
  Trash2,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import type {
  GUIAgentRewindsResponse,
  GUIAgentSessionDTO,
  GUIAgentSessionsResponse,
  GUIImageAttachment,
  GUIPaneInfo,
  GUIPermissionEntry,
  GUIRewindPointDTO,
  GUITranscriptItem,
} from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

interface LongPaste {
  id: string
  text: string
  lines: number
}

export const PermissionCard: React.FC<{
  perm: GUIPermissionEntry
  onDecision: (decision: 'allow' | 'always' | 'deny') => void
}> = ({ perm, onDecision }) => {
  const [showFull, setShowFull] = useState(false)
  const riskColor =
    perm.risk === 'high' ? 'var(--danger)' : perm.risk === 'medium' ? 'var(--warning)' : 'var(--info)'

  return (
    <div
      data-testid={`perm-card-${perm.id}`}
      className="rounded-[var(--radius)] p-3 flex flex-col gap-2"
      style={{
        background: `color-mix(in srgb, ${riskColor} 8%, var(--surface))`,
        border: `1px solid color-mix(in srgb, ${riskColor} 55%, var(--border))`,
      }}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <ShieldAlert size={14} style={{ color: riskColor }} className="shrink-0" />
          <span className="font-semibold text-[12.5px] truncate">Permission Required</span>
          {perm.risk && (
            <span
              className="px-1.5 py-0.5 rounded text-[9.5px] uppercase font-semibold"
              style={{ background: `color-mix(in srgb, ${riskColor} 20%, transparent)`, color: riskColor }}
            >
              {perm.risk} risk
            </span>
          )}
        </div>
        {perm.toolName && (
          <span className="text-[10.5px] font-mono-code" style={{ color: 'var(--muted)' }}>
            {perm.toolName}
          </span>
        )}
      </div>

      <div className="text-[12.5px] font-medium break-words">{perm.title}</div>
      {perm.detail && perm.detail !== perm.title && (
        <div
          className="px-2 py-1.5 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code break-all whitespace-pre-wrap"
          style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
        >
          {perm.detail}
        </div>
      )}

      {perm.fullDetail && (
        <div>
          <button
            type="button"
            onClick={() => setShowFull((v) => !v)}
            className="inline-flex items-center gap-1 text-[11px]"
            style={{ color: 'var(--muted)' }}
          >
            {showFull ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
            <span>{showFull ? 'Hide full payload' : 'View full payload'}</span>
          </button>
          {showFull && (
            <pre
              className="mt-1 p-2 rounded-[var(--radius-sm)] text-[11px] font-mono-code max-h-48 overflow-auto whitespace-pre-wrap break-all"
              style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
            >
              {perm.fullDetail}
            </pre>
          )}
        </div>
      )}

      <div className="flex items-center gap-2 pt-0.5">
        <button
          type="button"
          onClick={() => onDecision('allow')}
          className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
          style={{ background: 'var(--success)', color: '#0e1412' }}
        >
          Allow Once
        </button>
        {perm.canAlways && (
          <button
            type="button"
            onClick={() => onDecision('always')}
            className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            Allow Always
          </button>
        )}
        <button
          type="button"
          onClick={() => onDecision('deny')}
          className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
          style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
        >
          Deny
        </button>
      </div>
    </div>
  )
}

const ToolCard: React.FC<{ item: GUITranscriptItem }> = ({ item }) => {
  const [open, setOpen] = useState(false)
  const isRunning = item.toolStatus === 'running'
  const isFailed = item.toolStatus === 'failed'
  const icon = isRunning ? (
    <Loader2 size={12} className="animate-spin" style={{ color: 'var(--accent)' }} />
  ) : isFailed ? (
    <AlertTriangle size={12} style={{ color: 'var(--danger)' }} />
  ) : (
    <Check size={12} style={{ color: 'var(--success)' }} />
  )

  return (
    <div
      className="rounded-[var(--radius-sm)] overflow-hidden"
      style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
    >
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="w-full px-2.5 py-1.5 flex items-center justify-between gap-2 text-left hover:bg-[var(--raised)]"
      >
        <div className="flex items-center gap-2 min-w-0">
          {icon}
          <span className="font-mono-code text-[11.5px] font-medium shrink-0" style={{ color: 'var(--fg)' }}>
            {item.toolName || item.title || 'tool'}
          </span>
          {(item.summary || item.args) && (
            <span className="text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
              {item.summary || item.args}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1.5 shrink-0 text-[10.5px] tabular-nums" style={{ color: 'var(--muted)' }}>
          {item.durationMs ? <span>{item.durationMs}ms</span> : null}
          {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
        </div>
      </button>
      {open && (item.args || item.detail || item.text) && (
        <div
          className="px-2.5 py-2 text-[11px] font-mono-code max-h-64 overflow-auto"
          style={{ background: 'var(--bg)', borderTop: '1px solid var(--border)' }}
        >
          {item.args && (
            <div className="mb-1.5 whitespace-pre-wrap break-all" style={{ color: 'var(--muted)' }}>
              {item.args}
            </div>
          )}
          {item.isDiff && (item.detail || item.text) ? (
            <div className="flex flex-col">
              {(item.detail || item.text).split('\n').map((line, i) => {
                const bg = line.startsWith('+') && !line.startsWith('+++')
                  ? 'var(--diff-add-bg)'
                  : line.startsWith('-') && !line.startsWith('---')
                    ? 'var(--diff-del-bg)'
                    : 'transparent'
                const fg = line.startsWith('+') && !line.startsWith('+++')
                  ? 'var(--diff-add-fg)'
                  : line.startsWith('-') && !line.startsWith('---')
                    ? 'var(--diff-del-fg)'
                    : line.startsWith('@@')
                      ? 'var(--info)'
                      : 'var(--fg)'
                return (
                  <div key={i} className="px-1 whitespace-pre" style={{ background: bg, color: fg }}>
                    {line || ' '}
                  </div>
                )
              })}
            </div>
          ) : (
            <pre className="whitespace-pre-wrap break-all m-0">{item.detail || item.text}</pre>
          )}
        </div>
      )}
    </div>
  )
}

const ThinkingBlock: React.FC<{ item: GUITranscriptItem }> = ({ item }) => {
  const [open, setOpen] = useState(!item.collapsed)
  return (
    <div className="rounded-[var(--radius-sm)]" style={{ background: 'color-mix(in srgb, var(--surface) 60%, transparent)' }}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="w-full px-2.5 py-1 flex items-center gap-1.5 text-[11px] hover:bg-[var(--raised)] rounded-[var(--radius-sm)]"
        style={{ color: 'var(--muted)' }}
      >
        {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
        <span className="italic">{item.finished ? 'Thought' : 'Thinking...'}</span>
        {item.durationMs ? (
          <span className="tabular-nums opacity-75">({(item.durationMs / 1000).toFixed(1)}s)</span>
        ) : null}
      </button>
      {open && item.text && (
        <div
          className="px-3 pb-2 pt-0.5 text-[12px] whitespace-pre-wrap italic leading-relaxed"
          style={{ color: 'var(--muted)' }}
        >
          {item.text}
        </div>
      )}
    </div>
  )
}

function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

export const AgentPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    snapshot,
    agentSnapshots,
    refreshAgent,
    sendAgentPrompt,
    agentOp,
    approvePermission,
    newTab,
    pendingCitation,
    clearCitation,
    toast,
  } = useWorkbenchStore()

  const ag = agentSnapshots[pane.uid]
  const [prompt, setPrompt] = useState('')
  const [images, setImages] = useState<GUIImageAttachment[]>([])
  const [pastes, setPastes] = useState<LongPaste[]>([])
  const [editingPaste, setEditingPaste] = useState<string | null>(null)
  const [effort, setEffort] = useState('')
  const [planOpen, setPlanOpen] = useState(true)

  // Phase 4: History, Rewind, Slash autocomplete
  const [historyOpen, setHistoryOpen] = useState(false)
  const [historyQuery, setHistoryQuery] = useState('')
  const [sessions, setSessions] = useState<GUIAgentSessionDTO[]>([])
  const [rewindOpen, setRewindOpen] = useState(false)
  const [rewindPoints, setRewindPoints] = useState<GUIRewindPointDTO[]>([])
  const [restoreFiles, setRestoreFiles] = useState(true)
  const [slashCursor, setSlashCursor] = useState(0)

  const scrollRef = useRef<HTMLDivElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const stickBottomRef = useRef(true)

  useEffect(() => {
    void refreshAgent(pane.uid)
  }, [pane.uid, refreshAgent])

  useEffect(() => {
    if (pendingCitation && pendingCitation.targetKind === 'agent' && pane.active) {
      setPrompt((prev) => (prev ? `${prev} ${pendingCitation.text} ` : `${pendingCitation.text} `))
      clearCitation()
      textareaRef.current?.focus()
    }
  }, [pendingCitation, pane.active, clearCitation])

  useEffect(() => {
    if (ag?.reasoningEffort && !effort) {
      setEffort(ag.reasoningEffort)
    }
  }, [ag?.reasoningEffort, effort])

  const items = ag?.items || []
  const perms = ag?.permissions || []
  const plan = ag?.plan || []
  const queued = ag?.queued || []
  const availableModels = ag?.availableModels || []
  const availableAgents = ag?.availableAgents || []
  const slashCommands = ag?.slashCommands || []
  const launchTools = snapshot?.launchTools || []

  const slashToken = /^\/([^\s\n]*)$/.exec(prompt)
  const slashMatches = slashToken
    ? slashCommands
        .filter((c) => c.name.toLowerCase().includes(slashToken[1].toLowerCase()))
        .slice(0, 12)
    : []

  const loadSessions = async (q = '') => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIAgentSessionsResponse>(activeProjectId, 'gui.agent.sessions', {
        target: pane.uid,
        query: q,
        limit: 40,
      })
      setSessions(res.sessions || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load sessions', 'danger')
    }
  }

  const loadRewinds = async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIAgentRewindsResponse>(activeProjectId, 'gui.agent.rewinds', {
        target: pane.uid,
      })
      setRewindPoints(res.points || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load checkpoints', 'danger')
    }
  }

  const handleRewind = async (pt: GUIRewindPointDTO) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<{ ok: boolean; message?: string }>(activeProjectId, 'gui.agent.rewind', {
        target: pane.uid,
        checkpointId: pt.checkpointId,
        beforeNodeId: pt.beforeNodeId,
        restoreFiles,
      })
      setRewindOpen(false)
      await refreshAgent(pane.uid)
      toast(res.message || 'Rewound session', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Rewind failed', 'danger')
    }
  }

  useEffect(() => {
    if (stickBottomRef.current && scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight
    }
  }, [items.length, perms.length, ag?.turnActive])

  const handleScroll = () => {
    const el = scrollRef.current
    if (!el) return
    stickBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 90
  }

  const readImageFile = (file: File) => {
    if (!file.type.startsWith('image/')) return
    const reader = new FileReader()
    reader.onload = () => {
      const result = String(reader.result || '')
      const comma = result.indexOf(',')
      const data = comma >= 0 ? result.slice(comma + 1) : result
      setImages((prev) => [...prev, { label: file.name || 'image', mimeType: file.type, data }])
    }
    reader.readAsDataURL(file)
  }

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const files = Array.from(e.clipboardData.files || [])
    const imgFiles = files.filter((f) => f.type.startsWith('image/'))
    if (imgFiles.length > 0) {
      e.preventDefault()
      imgFiles.forEach(readImageFile)
      return
    }
    const text = e.clipboardData.getData('text/plain')
    const lines = text.split('\n').length
    if (lines > 6 || text.length > 600) {
      e.preventDefault()
      setPastes((prev) => [
        ...prev,
        { id: `p-${Date.now()}-${Math.random().toString(36).slice(2, 5)}`, text, lines },
      ])
    }
  }

  const handleSubmit = async (queue = false) => {
    const parts = [
      ...pastes.map((p) => p.text),
      prompt.trim(),
    ].filter(Boolean)
    const finalPrompt = parts.join('\n\n')
    if (!finalPrompt && images.length === 0) return

    setPrompt('')
    setPastes([])
    const attach = images
    setImages([])
    setEditingPaste(null)
    stickBottomRef.current = true
    await sendAgentPrompt(pane.uid, finalPrompt, {
      images: attach.length > 0 ? attach : undefined,
      queue,
      followUp: queue,
      effort: effort || undefined,
    })
  }

  const ctxWindow = ag?.contextWindow || ag?.fallbackWindow || 0
  const ctxPct = ctxWindow > 0 ? Math.min(100, Math.round(((ag?.lastPrompt || 0) / ctxWindow) * 100)) : 0
  const cachePct =
    ag && ag.lastPrompt > 0 ? Math.min(100, Math.round((ag.lastCacheRead / ag.lastPrompt) * 100)) : 0

  return (
    <div
      className="flex flex-col w-full h-full min-w-0 min-h-0"
      style={{ background: 'var(--bg)' }}
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        const files = Array.from(e.dataTransfer.files || []).filter((f) => f.type.startsWith('image/'))
        if (files.length > 0) {
          e.preventDefault()
          files.forEach(readImageFile)
        }
      }}
    >
      {/* Agent Sub-Toolbar */}
      <div
        className="px-2.5 h-8 flex items-center justify-between gap-2 shrink-0 select-none overflow-x-auto"
        style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <Sparkles size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />
          {/* Agent switcher */}
          {availableAgents.length > 0 && (
            <select
              aria-label="Switch agent"
              value={ag?.agentId || 'dodo'}
              onChange={(e) => void agentOp(pane.uid, 'switch', { value: e.target.value })}
              className="h-6 px-1.5 rounded text-[11px] font-medium outline-none max-w-[130px]"
              style={{ background: 'var(--bg)', color: 'var(--accent)', border: '1px solid var(--border)' }}
              title="Switch Agent (Native / ACP)"
            >
              {availableAgents.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.label}
                </option>
              ))}
            </select>
          )}
          {/* Model selector */}
          <select
            value={ag?.providerId && ag?.model ? `${ag.providerId}/${ag.model}` : ''}
            onChange={(e) => {
              const val = e.target.value
              if (!val) return
              const slash = val.indexOf('/')
              if (slash > 0) {
                void agentOp(pane.uid, 'model', { providerId: val.slice(0, slash), value: val.slice(slash + 1) })
              }
            }}
            className="h-6 px-1.5 rounded text-[11px] font-mono-code outline-none max-w-[190px]"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          >
            {(!ag?.model || !availableModels.some((m) => m.providerId === ag.providerId && m.model === ag.model)) && (
              <option value={ag?.providerId && ag?.model ? `${ag.providerId}/${ag.model}` : ''}>
                {ag?.model || 'No model configured'}
              </option>
            )}
            {availableModels.map((m) => (
              <option key={`${m.providerId}/${m.model}`} value={`${m.providerId}/${m.model}`}>
                {m.label}
              </option>
            ))}
          </select>

          {/* Mode selector */}
          <select
            value={ag?.mode || 'auto'}
            onChange={(e) => void agentOp(pane.uid, 'mode', { value: e.target.value })}
            className="h-6 px-1.5 rounded text-[11px] font-medium outline-none"
            style={{
              background: ag?.mode === 'bypass' ? 'color-mix(in srgb, var(--danger) 18%, var(--bg))' : 'var(--bg)',
              color: ag?.mode === 'bypass' ? 'var(--danger)' : 'var(--fg)',
              border: '1px solid var(--border)',
            }}
          >
            <option value="auto">auto</option>
            <option value="plan">plan</option>
            <option value="ask">ask</option>
            <option value="bypass">bypass</option>
          </select>

          {/* Effort selector */}
          <select
            value={effort}
            onChange={(e) => setEffort(e.target.value)}
            className="h-6 px-1.5 rounded text-[11px] outline-none hidden sm:block"
            style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
            title="Reasoning Effort"
          >
            <option value="">effort: default</option>
            <option value="off">effort: off</option>
            <option value="low">effort: low</option>
            <option value="medium">effort: med</option>
            <option value="high">effort: high</option>
            <option value="max">effort: max</option>
          </select>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {ag?.turnActive && (
            <button
              type="button"
              onClick={() => void agentOp(pane.uid, 'cancel')}
              className="h-6 px-2 rounded text-[11px] font-medium inline-flex items-center gap-1"
              style={{ background: 'color-mix(in srgb, var(--danger) 18%, transparent)', color: 'var(--danger)' }}
            >
              <Square size={10} />
              <span>Stop</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              const next = !historyOpen
              setHistoryOpen(next)
              setRewindOpen(false)
              if (next) void loadSessions(historyQuery)
            }}
            title="Session History"
            className="h-6 px-1.5 rounded text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)]"
            style={{ color: historyOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <History size={12} />
            <span className="hidden md:inline">History</span>
          </button>
          <button
            type="button"
            onClick={() => {
              const next = !rewindOpen
              setRewindOpen(next)
              setHistoryOpen(false)
              if (next) void loadRewinds()
            }}
            title="Rewind Checkpoints"
            className="h-6 px-1.5 rounded text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)]"
            style={{ color: rewindOpen ? 'var(--warning)' : 'var(--muted)' }}
          >
            <RotateCcw size={11} />
            <span className="hidden md:inline">Rewind</span>
            {(ag?.rewindCount || 0) > 0 && (
              <span className="text-[9.5px] tabular-nums" style={{ color: 'var(--warning)' }}>
                {ag!.rewindCount}
              </span>
            )}
          </button>
          <button
            type="button"
            onClick={() => void agentOp(pane.uid, 'compact')}
            className="h-6 px-2 rounded text-[11px] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            Compact
          </button>
          <button
            type="button"
            onClick={() => void agentOp(pane.uid, 'clear')}
            title="Clear Conversation"
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <Trash2 size={12} />
          </button>
        </div>
      </div>

      {/* Session History Overlay Panel */}
      {historyOpen && (
        <div
          className="px-3 py-2.5 flex flex-col gap-2 shrink-0 max-h-60 overflow-y-auto"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
          data-testid="agent-history-panel"
        >
          <div className="flex items-center gap-2">
            <div className="relative flex-1">
              <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
              <input
                value={historyQuery}
                onChange={(e) => {
                  setHistoryQuery(e.target.value)
                  void loadSessions(e.target.value)
                }}
                placeholder="Search saved sessions..."
                className="w-full h-7 pl-6 pr-2 rounded text-[11.5px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            </div>
            <button type="button" onClick={() => setHistoryOpen(false)} style={{ color: 'var(--muted)' }}>
              <X size={13} />
            </button>
          </div>
          {sessions.length === 0 ? (
            <div className="text-[11.5px] py-2" style={{ color: 'var(--muted)' }}>No saved sessions found.</div>
          ) : (
            <div className="flex flex-col gap-1">
              {sessions.map((s) => (
                <div
                  key={s.sessionId}
                  className="px-2 py-1.5 rounded flex items-center justify-between gap-2"
                  style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="text-[12px] font-medium truncate">{s.title || s.sessionId}</div>
                    <div className="text-[10px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {s.model || ''} {s.turnCount ? `· ${s.turnCount} turns` : ''} {s.totalCostUsd ? `· $${s.totalCostUsd.toFixed(4)}` : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      void agentOp(pane.uid, 'resume', { value: s.sessionId })
                      setHistoryOpen(false)
                    }}
                    className="h-6 px-2 rounded text-[10.5px] font-semibold shrink-0"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    Resume
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Checkpoint Rewind Overlay Panel */}
      {rewindOpen && (
        <div
          className="px-3 py-2.5 flex flex-col gap-2 shrink-0 max-h-60 overflow-y-auto"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
          data-testid="agent-rewind-panel"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11.5px] font-semibold">Rewind Checkpoints</span>
            <div className="flex items-center gap-3">
              <label className="inline-flex items-center gap-1 text-[11px]" style={{ color: 'var(--muted)' }}>
                <input
                  type="checkbox"
                  checked={restoreFiles}
                  onChange={(e) => setRestoreFiles(e.target.checked)}
                />
                Restore modified files
              </label>
              <button type="button" onClick={() => setRewindOpen(false)} style={{ color: 'var(--muted)' }}>
                <X size={13} />
              </button>
            </div>
          </div>
          {rewindPoints.length === 0 ? (
            <div className="text-[11.5px] py-2" style={{ color: 'var(--muted)' }}>No rewind points in this session yet.</div>
          ) : (
            <div className="flex flex-col gap-1">
              {rewindPoints.map((pt, idx) => (
                <div
                  key={`${pt.checkpointId}-${pt.beforeNodeId}-${idx}`}
                  className="px-2 py-1.5 rounded flex items-center justify-between gap-2"
                  style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="text-[12px] truncate">{pt.prompt || '(turn)'}</div>
                    <div className="text-[10px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {pt.filesCount} file(s){pt.files?.length ? `: ${pt.files.slice(0, 3).join(', ')}` : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => void handleRewind(pt)}
                    className="h-6 px-2 rounded text-[10.5px] font-semibold shrink-0"
                    style={{ background: 'var(--warning)', color: '#101318' }}
                  >
                    Rewind
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Plan checklist banner */}
      {plan.length > 0 && (
        <div
          className="px-3 py-1.5 text-[11.5px] shrink-0"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
        >
          <button
            type="button"
            onClick={() => setPlanOpen((v) => !v)}
            className="flex items-center gap-1.5 font-medium"
            style={{ color: 'var(--accent)' }}
          >
            {planOpen ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
            <span>Plan ({plan.filter((p) => p.status === 'completed').length}/{plan.length})</span>
          </button>
          {planOpen && (
            <ul className="mt-1 pl-4 flex flex-col gap-0.5">
              {plan.map((pe, i) => (
                <li key={i} className="flex items-center gap-1.5 text-[11.5px]" style={{ color: pe.status === 'completed' ? 'var(--muted)' : 'var(--fg)' }}>
                  <span style={{ color: pe.status === 'completed' ? 'var(--success)' : pe.status === 'in_progress' ? 'var(--accent)' : 'var(--disabled)' }}>
                    {pe.status === 'completed' ? '✓' : pe.status === 'in_progress' ? '◉' : '○'}
                  </span>
                  <span className={pe.status === 'completed' ? 'line-through opacity-75' : ''}>{pe.content}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {/* Transcript Scroll Area */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="flex-1 min-h-0 overflow-y-auto px-4 py-3 flex flex-col"
        style={{ gap: 'var(--msg-gap)' }}
      >
        {items.length === 0 && perms.length === 0 ? (
          <div className="my-auto max-w-xl w-full mx-auto flex flex-col items-center gap-4 py-6">
            <div className="text-center">
              <div className="text-[18px] font-semibold tracking-tight flex items-center justify-center gap-2">
                <Sparkles size={18} style={{ color: 'var(--accent)' }} />
                <span>Start with dodo</span>
              </div>
              <p className="text-[12.5px] mt-1" style={{ color: 'var(--muted)' }}>
                Type a prompt below for the native agent, or quick-launch an installed CLI agent in a dedicated terminal tab.
              </p>
            </div>

            <div className="grid grid-cols-2 sm:grid-cols-3 gap-2 w-full">
              {launchTools.map((tool) => (
                <button
                  key={tool.id}
                  type="button"
                  onClick={() => void newTab('terminal', tool.id)}
                  className="p-3 rounded-[var(--radius)] text-left transition-colors hover:bg-[var(--raised)] flex flex-col gap-1"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                >
                  <div className="flex items-center justify-between gap-1">
                    <span className="font-semibold text-[12.5px]">{tool.label}</span>
                    <Bot size={13} style={{ color: 'var(--accent)' }} />
                  </div>
                  <span className="text-[10.5px]" style={{ color: tool.hooked ? 'var(--success)' : 'var(--muted)' }}>
                    {tool.hooked ? 'hooked CLI' : 'installed CLI'}
                  </span>
                </button>
              ))}
              <button
                type="button"
                onClick={() => void newTab('terminal')}
                className="p-3 rounded-[var(--radius)] text-left transition-colors hover:bg-[var(--raised)] flex flex-col gap-1"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <div className="flex items-center justify-between gap-1">
                  <span className="font-semibold text-[12.5px]">Terminal</span>
                  <Terminal size={13} style={{ color: 'var(--success)' }} />
                </div>
                <span className="text-[10.5px]" style={{ color: 'var(--muted)' }}>
                  real PTY shell
                </span>
              </button>
            </div>
          </div>
        ) : (
          <>
            {items.map((item) => {
              if (item.kind === 'user') {
                return (
                  <div
                    key={item.id}
                    className="rounded-[var(--radius)] max-w-[92%] self-end"
                    style={{
                      padding: 'var(--msg-pad)',
                      background: 'var(--selection)',
                      border: '1px solid color-mix(in srgb, var(--accent) 35%, var(--border))',
                    }}
                  >
                    <div className="text-[10px] uppercase tracking-wider font-semibold mb-1" style={{ color: 'var(--accent)' }}>
                      You
                    </div>
                    <div className="whitespace-pre-wrap break-words text-[var(--ui-fs)]">{item.text}</div>
                  </div>
                )
              }
              if (item.kind === 'thinking') {
                return <ThinkingBlock key={item.id} item={item} />
              }
              if (item.kind === 'tool') {
                return <ToolCard key={item.id} item={item} />
              }
              if (item.kind === 'error') {
                return (
                  <div
                    key={item.id}
                    className="rounded-[var(--radius-sm)] px-3 py-2 text-[12px] whitespace-pre-wrap"
                    style={{
                      background: 'color-mix(in srgb, var(--danger) 12%, var(--surface))',
                      border: '1px solid color-mix(in srgb, var(--danger) 50%, transparent)',
                      color: 'var(--danger)',
                    }}
                  >
                    {item.text}
                  </div>
                )
              }
              if (item.kind === 'system') {
                return (
                  <div
                    key={item.id}
                    className="text-[11px] px-2.5 py-1 rounded text-center mx-auto"
                    style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                  >
                    {item.text}
                  </div>
                )
              }
              return (
                <div key={item.id} className="group relative max-w-full">
                  <div className="dodo-md">
                    <ReactMarkdown remarkPlugins={[remarkGfm]}>{item.text}</ReactMarkdown>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      void navigator.clipboard?.writeText(item.text)
                      toast('Copied message', 'success')
                    }}
                    className="opacity-0 group-hover:opacity-100 absolute top-0 right-0 h-6 px-1.5 rounded inline-flex items-center gap-1 text-[10px] hover:bg-[var(--raised)]"
                    style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                  >
                    <Copy size={10} />
                    <span>Copy</span>
                  </button>
                </div>
              )
            })}

            {/* Inline Permission Approval Cards */}
            {perms.map((perm) => (
              <PermissionCard
                key={perm.id}
                perm={perm}
                onDecision={(dec) => void approvePermission(pane.uid, perm.id, dec)}
              />
            ))}

            {ag?.turnActive && perms.length === 0 && (
              <div className="inline-flex items-center gap-2 text-[12px]" style={{ color: 'var(--muted)' }}>
                <Loader2 size={13} className="animate-spin" style={{ color: 'var(--accent)' }} />
                <span>Generating response...</span>
              </div>
            )}
          </>
        )}
      </div>

      {/* Composer */}
      <div className="px-3 pb-2.5 pt-1.5 shrink-0" style={{ borderTop: '1px solid var(--border)', background: 'var(--surface)' }}>
        {/* Queued messages bar */}
        {queued.length > 0 && (
          <div className="mb-1.5 px-2 py-1 rounded text-[11px] flex items-center gap-1.5" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
            <span className="font-semibold" style={{ color: 'var(--accent)' }}>Queued ({queued.length}):</span>
            <span className="truncate">{queued[0]}</span>
          </div>
        )}

        {/* Long paste chips & image attachments */}
        {(pastes.length > 0 || images.length > 0) && (
          <div className="mb-1.5 flex flex-wrap gap-1.5">
            {pastes.map((ps) => (
              <div
                key={ps.id}
                className="inline-flex items-center gap-1.5 px-2 py-1 rounded text-[11px] font-mono-code"
                style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
              >
                <button type="button" onClick={() => setEditingPaste(editingPaste === ps.id ? null : ps.id)} className="hover:underline">
                  Pasted {ps.lines} lines
                </button>
                <button type="button" onClick={() => setPastes((prev) => prev.filter((x) => x.id !== ps.id))}>
                  <X size={11} />
                </button>
              </div>
            ))}
            {images.map((im, idx) => (
              <div
                key={idx}
                className="inline-flex items-center gap-1.5 px-1.5 py-1 rounded text-[11px]"
                style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
              >
                <img
                  src={`data:${im.mimeType};base64,${im.data}`}
                  alt={im.label || 'attachment'}
                  className="w-6 h-6 object-cover rounded"
                />
                <span className="max-w-[100px] truncate">{im.label || 'image'}</span>
                <button type="button" onClick={() => setImages((prev) => prev.filter((_, i) => i !== idx))}>
                  <X size={11} />
                </button>
              </div>
            ))}
          </div>
        )}

        {editingPaste && (
          <textarea
            value={pastes.find((p) => p.id === editingPaste)?.text || ''}
            onChange={(e) => {
              const val = e.target.value
              setPastes((prev) => prev.map((p) => (p.id === editingPaste ? { ...p, text: val, lines: val.split('\n').length } : p)))
            }}
            rows={5}
            className="w-full mb-1.5 p-2 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code outline-none resize-y"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
          />
        )}

        <div className="relative">
          {slashMatches.length > 0 && (
            <div
              data-testid="slash-autocomplete"
              className="absolute bottom-full left-0 right-0 mb-1.5 rounded-[var(--radius-sm)] shadow-xl max-h-48 overflow-y-auto p-1 z-30"
              style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
            >
              {slashMatches.map((cmd, idx) => (
                <button
                  key={cmd.name}
                  type="button"
                  onMouseEnter={() => setSlashCursor(idx)}
                  onClick={() => {
                    setPrompt(`${cmd.name} `)
                    setSlashCursor(0)
                    textareaRef.current?.focus()
                  }}
                  className="w-full px-2 py-1 rounded text-left flex items-center justify-between gap-2 text-[11.5px]"
                  style={{ background: idx === slashCursor ? 'var(--selection)' : 'transparent' }}
                >
                  <span className="font-mono-code font-medium" style={{ color: 'var(--accent)' }}>{cmd.name}</span>
                  <span className="text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>{cmd.description}</span>
                </button>
              ))}
            </div>
          )}
          <div
            className="rounded-[var(--radius)] p-2 flex items-end gap-2"
            style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
          >
            <textarea
              ref={textareaRef}
              value={prompt}
              onChange={(e) => {
                setPrompt(e.target.value)
                setSlashCursor(0)
              }}
              onPaste={handlePaste}
              onKeyDown={(e) => {
                if (slashMatches.length > 0) {
                  if (e.key === 'ArrowDown') {
                    e.preventDefault()
                    setSlashCursor((c) => Math.min(slashMatches.length - 1, c + 1))
                    return
                  }
                  if (e.key === 'ArrowUp') {
                    e.preventDefault()
                    setSlashCursor((c) => Math.max(0, c - 1))
                    return
                  }
                  if (e.key === 'Tab') {
                    e.preventDefault()
                    const picked = slashMatches[slashCursor] || slashMatches[0]
                    if (picked) setPrompt(`${picked.name} `)
                    return
                  }
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    setPrompt('')
                    return
                  }
                }
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault()
                  void handleSubmit(false)
                } else if (e.key === 'g' && e.ctrlKey) {
                  e.preventDefault()
                  void handleSubmit(true)
                }
              }}
              rows={2}
              placeholder="Ask dodo... (/ for commands & skills · Enter send · Shift+Enter newline)"
              className="flex-1 bg-transparent outline-none resize-none text-[var(--ui-fs)] max-h-40"
              style={{ color: 'var(--fg)' }}
            />
            <label
              title="Attach image"
              className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] cursor-pointer hover:bg-[var(--raised)] shrink-0"
              style={{ color: 'var(--muted)' }}
            >
              <ImagePlus size={14} />
              <input
                type="file"
                accept="image/*"
                multiple
                hidden
                onChange={(e) => {
                  Array.from(e.target.files || []).forEach(readImageFile)
                  e.target.value = ''
                }}
              />
            </label>
            <button
              type="button"
              onClick={() => void handleSubmit(false)}
              className="h-7 px-3 rounded-[var(--radius-sm)] inline-flex items-center gap-1 text-[12px] font-semibold shrink-0"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              <Send size={12} />
              <span>Send</span>
            </button>
          </div>
        </div>

        {/* Telemetry footer */}
        <div className="mt-1.5 flex items-center justify-between gap-2 text-[10.5px] font-mono-code tabular-nums" style={{ color: 'var(--muted)' }}>
          <div className="flex items-center gap-2.5 flex-wrap">
            {ctxWindow > 0 && (
              <span className="inline-flex items-center gap-1.5">
                <span>CTX</span>
                <span className="w-16 h-1.5 rounded-full overflow-hidden" style={{ background: 'var(--raised)' }}>
                  <span
                    className="block h-full rounded-full"
                    style={{
                      width: `${ctxPct}%`,
                      background: ctxPct > 85 ? 'var(--danger)' : ctxPct > 65 ? 'var(--warning)' : 'var(--accent)',
                    }}
                  />
                </span>
                <span>{ctxPct}% {fmtTokens(ag?.lastPrompt || 0)}/{fmtTokens(ctxWindow)}</span>
              </span>
            )}
            {cachePct > 0 && <span style={{ color: 'var(--info)' }}>CACHE {cachePct}%</span>}
            {ag?.hasPricing && ag.costUsd > 0 && <span>${ag.costUsd.toFixed(4)}</span>}
            {ag && ag.outputTokensPerSecond > 0 && <span>{ag.outputTokensPerSecond.toFixed(0)} t/s</span>}
          </div>
          <span className="opacity-70">{ag?.state || 'ready'}</span>
        </div>
      </div>
    </div>
  )
}
