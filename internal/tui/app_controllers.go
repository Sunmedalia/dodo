package tui

// Domain controller structs owned by App. Moving cohesive workflows off *App
// onto dedicated controllers prevents tui.App from acting as a 900-method God
// Object while keeping shared shell services (theme, rendering, event loop,
// notifications, ports) centralized on App.

type gitController struct {
	a             *App
	prStates      map[string]*prState
	issueStates   map[string]*issueState
	historyStates map[string]*gitHistoryState
	prSeq         uint64
	gitPushing    map[string]bool
}

func (c *gitController) cachedRootCount() int {
	if c == nil {
		return 0
	}
	return len(c.prStates) + len(c.issueStates) + len(c.historyStates)
}

func (c *gitController) pruneStaleRoots(liveRoots map[string]struct{}) {
	if c == nil {
		return
	}
	for root := range c.prStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.prStates, root)
		}
	}
	for root := range c.issueStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.issueStates, root)
		}
	}
	for root := range c.historyStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.historyStates, root)
		}
	}
}

type settingsController struct{ a *App }
type groupController struct{ a *App }
type modalController struct{ a *App }
type agentController struct{ a *App }
type diffController struct{ a *App }
type termController struct{ a *App }
type filesController struct{ a *App }
type inboxController struct{ a *App }
type composerController struct{ a *App }
type projectsController struct{ a *App }

func initControllers(a *App) {
	a.gitCtrl = &gitController{a: a}
	a.settingsCtrl = &settingsController{a: a}
	a.groupCtrl = &groupController{a: a}
	a.modalCtrl = &modalController{a: a}
	a.agentCtrl = &agentController{a: a}
	a.diffCtrl = &diffController{a: a}
	a.termUI = &termController{a: a}
	a.filesCtrl = &filesController{a: a}
	a.inboxCtrl = &inboxController{a: a}
	a.composerCtrl = &composerController{a: a}
	a.projectsCtrl = &projectsController{a: a}
}
