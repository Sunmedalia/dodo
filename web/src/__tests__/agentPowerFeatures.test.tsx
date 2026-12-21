import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { AgentPane } from '../components/panes/AgentPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('AgentPane Phase 4 power features', () => {
  const agentOp = vi.fn().mockResolvedValue(undefined)
  const refreshAgent = vi.fn().mockResolvedValue(undefined)

  beforeEach(() => {
    mockCallRPC.mockReset()
    agentOp.mockClear()
    refreshAgent.mockClear()

    mockCallRPC.mockImplementation(async (_proj: string, action: string) => {
      if (action === 'gui.agent.sessions') {
        return {
          sessions: [
            { sessionId: 'sess_1', title: 'Old Auth Session', model: 'gpt-4o', turnCount: 4, totalCostUsd: 0.012 },
          ],
        }
      }
      if (action === 'gui.agent.rewinds') {
        return {
          points: [
            { checkpointId: 'cp_1', beforeNodeId: 'node_1', prompt: 'Refactor auth', filesCount: 2, files: ['a.go', 'b.go'] },
          ],
        }
      }
      return { ok: true, message: 'Rewound 2 files' }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      agentSnapshots: {
        pn_ag1: {
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneUid: 'pn_ag1',
          paneRef: 'w1:t1:p1',
          revision: 1,
          agentId: 'dodo',
          agentName: 'Dodo',
          isNative: true,
          mode: 'auto',
          state: 'idle',
          turnActive: false,
          items: [],
          plan: [],
          permissions: [],
          queued: [],
          inputTokens: 0,
          outputTokens: 0,
          lastPrompt: 0,
          contextWindow: 0,
          lastCacheRead: 0,
          cacheReadTokens: 0,
          cacheWriteTokens: 0,
          costUsd: 0,
          outputTokensPerSecond: 0,
          availableModels: [],
          availableAgents: [{ id: 'dodo', label: 'Dodo (Native)', isNative: true }],
          slashCommands: [{ name: '/compact', description: 'Compact context' }],
          rewindCount: 1,
        },
      },
      refreshAgent,
      agentOp,
      sendAgentPrompt: vi.fn().mockResolvedValue(undefined),
      approvePermission: vi.fn().mockResolvedValue(undefined),
      newTab: vi.fn().mockResolvedValue(undefined),
      pendingCitation: null,
      clearCitation: vi.fn(),
      toast: vi.fn(),
    })
  })

  it('supports slash autocomplete, session resume, and checkpoint rewind', async () => {
    render(
      <AgentPane
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_ag1', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Agent', active: true }}
      />,
    )

    // Slash autocomplete
    const input = screen.getByPlaceholderText(/Ask dodo/i)
    fireEvent.change(input, { target: { value: '/com' } })
    expect(screen.getByTestId('slash-autocomplete')).toBeInTheDocument()
    fireEvent.click(screen.getByText('/compact'))
    expect((input as HTMLTextAreaElement).value).toBe('/compact ')

    // History modal & Resume
    fireEvent.click(screen.getByTitle('Session History'))
    await waitFor(() => expect(screen.getByText('Old Auth Session')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(agentOp).toHaveBeenCalledWith('pn_ag1', 'resume', { value: 'sess_1' })

    // Rewind modal & action
    fireEvent.click(screen.getByTitle('Rewind Checkpoints'))
    await waitFor(() => expect(screen.getByText('Refactor auth')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Rewind' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'gui.agent.rewind', {
        target: 'pn_ag1',
        checkpointId: 'cp_1',
        beforeNodeId: 'node_1',
        restoreFiles: true,
      })
    })
  })
})
