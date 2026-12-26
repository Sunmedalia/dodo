package main

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

func buildV2CrossTodosFetcher(cfgPath, activeRoot string, activeTasks appport.TaskPort) func(context.Context) ([]appport.ProjectTodoSnapshot, error) {
	canonActive := ""
	if activeRoot != "" {
		canonActive = daemon.CanonicalPath(activeRoot)
	}
	return func(ctx context.Context) ([]appport.ProjectTodoSnapshot, error) {
		now := time.Now().Format(time.RFC3339)
		var snaps []appport.ProjectTodoSnapshot
		if activeTasks != nil {
			runs, err := activeTasks.ListRuns(ctx)
			snap := appport.ProjectTodoSnapshot{
				ProjectRoot:  canonActive,
				ProjectName:  filepath.Base(canonActive),
				Online:       err == nil,
				LastSyncedAt: now,
				Runs:         runs,
			}
			if err != nil {
				snap.Error = err.Error()
			}
			snaps = append(snaps, snap)
		}
		if cfgPath == "" {
			return snaps, nil
		}
		rows, err := daemon.Projects(cfgPath)
		if err != nil {
			return snaps, nil
		}
		var others []daemon.Project
		for _, row := range rows {
			if row.Missing || row.Root == "" {
				continue
			}
			canon := daemon.CanonicalPath(row.Root)
			if canon == "" || canon == canonActive {
				continue
			}
			row.Root = canon
			others = append(others, row)
		}
		if len(others) == 0 {
			return snaps, nil
		}
		remote := make([]appport.ProjectTodoSnapshot, len(others))
		var wg sync.WaitGroup
		for i, proj := range others {
			wg.Add(1)
			go func(idx int, p daemon.Project) {
				defer wg.Done()
				name := filepath.Base(p.Root)
				if p.Socket == "" || p.Unavailable {
					remote[idx] = appport.ProjectTodoSnapshot{
						ProjectRoot:  p.Root,
						ProjectName:  name,
						Online:       false,
						Error:        "project daemon offline",
						LastSyncedAt: now,
					}
					return
				}
				cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				c := client.NewRPCClient(p.Socket, client.Options{})
				runs, rErr := c.Tasks.ListRuns(cctx)
				if rErr != nil {
					remote[idx] = appport.ProjectTodoSnapshot{
						ProjectRoot:  p.Root,
						ProjectName:  name,
						Online:       false,
						Error:        rErr.Error(),
						LastSyncedAt: now,
					}
					return
				}
				remote[idx] = appport.ProjectTodoSnapshot{
					ProjectRoot:  p.Root,
					ProjectName:  name,
					Online:       true,
					LastSyncedAt: time.Now().Format(time.RFC3339),
					Runs:         runs,
				}
			}(i, proj)
		}
		wg.Wait()
		return append(snaps, remote...), nil
	}
}
