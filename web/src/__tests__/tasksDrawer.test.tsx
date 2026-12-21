import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { TasksDrawer } from '../components/chrome/TasksDrawer'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('TasksDrawer', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, action: string, payload?: unknown) => {
      const p = payload as { op?: string } | undefined
      if (action === 'mux.orchestration' && p?.op === 'run.list') {
        return {
          runs: [
            {
              runId: 'run_1',
              title: 'Phase 3 Rollout',
              maxParallel: 3,
              status: 'blocked',
              tasks: [
                {
                  taskId: 'task_a',
                  title: 'Build API',
                  spec: 'Implement endpoints',
                  agent: 'dodo',
                  worktree: 'new',
                  status: 'succeeded',
                },
                {
                  taskId: 'task_b',
                  title: 'Add GUI',
                  spec: 'Wire drawer',
                  agent: 'claude',
                  worktree: 'new',
                  dependsOn: ['task_a'],
                  status: 'blocked',
                  gates: [
                    {
                      gateId: 'gate_1',
                      question: 'Use JWT or cookie?',
                      options: ['Cookie', 'JWT'],
                    },
                  ],
                },
              ],
            },
          ],
        }
      }
      return { ok: true, runId: 'run_1' }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      tasksDrawerOpen: true,
      orchestrationRevision: 0,
      setTasksDrawerOpen: vi.fn(),
      focusPane: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
    })
  })

  it('renders Kanban columns, resolves a Decision Gate, and switches to DAG view', async () => {
    render(<TasksDrawer />)

    await waitFor(() => expect(screen.getByText('Build API')).toBeInTheDocument())
    expect(screen.getByText('Add GUI')).toBeInTheDocument()
    expect(screen.getByText('Use JWT or cookie?')).toBeInTheDocument()

    // Resolve gate via option button
    fireEvent.click(screen.getByRole('button', { name: 'Cookie' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.orchestration', {
        op: 'gate.resolve',
        id: 'gate_1',
        choice: 'Cookie',
      })
    })

    // Switch to DAG SVG view
    fireEvent.click(screen.getByRole('button', { name: /^dag$/i }))
    expect(screen.getByTestId('tasks-dag-svg')).toBeInTheDocument()
  })
})
