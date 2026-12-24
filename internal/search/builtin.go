package search

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// MatchGlob matches path segments independently: * never crosses /, while ** does.
func MatchGlob(pattern, name string) bool {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	name = filepath.ToSlash(name)
	anchored := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if !anchored && !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	return globSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func globSegments(p, n []string) bool {
	if len(p) == 0 {
		return len(n) == 0
	}
	if p[0] == "**" {
		if globSegments(p[1:], n) {
			return true
		}
		return len(n) > 0 && globSegments(p, n[1:])
	}
	if len(n) == 0 {
		return false
	}
	ok, _ := path.Match(p[0], n[0])
	return ok && globSegments(p[1:], n[1:])
}

type ignoreRule struct {
	base, pattern     string
	negate, directory bool
	prefix            string
	simple            bool
	name              globPart
	segments          []globPart
}

type globPart struct {
	kind    byte // '=' literal, '>' "*suffix", '<' "prefix*", '*' any, 'm' path.Match, '!' "**"
	pattern string
	literal string
}

func compileGlobPart(pattern string) globPart {
	g := globPart{kind: 'm', pattern: pattern}
	meta := func(s string) bool { return strings.ContainsAny(s, "*?[\\") }
	switch {
	case pattern == "**":
		g.kind = '!'
	case pattern == "*":
		g.kind = '*'
	case !meta(pattern):
		g.kind, g.literal = '=', pattern
	case strings.HasPrefix(pattern, "*") && !meta(pattern[1:]):
		g.kind, g.literal = '>', pattern[1:]
	case strings.HasSuffix(pattern, "*") && !meta(pattern[:len(pattern)-1]):
		g.kind, g.literal = '<', pattern[:len(pattern)-1]
	}
	return g
}

func (g globPart) match(element string) bool {
	switch g.kind {
	case '=':
		return element == g.literal
	case '>':
		return strings.HasSuffix(element, g.literal)
	case '<':
		return strings.HasPrefix(element, g.literal)
	case '*':
		return true
	}
	ok, _ := path.Match(g.pattern, element)
	return ok
}

func compiledSegments(p []globPart, n []string) bool {
	if len(p) == 0 {
		return len(n) == 0
	}
	if p[0].kind == '!' {
		if compiledSegments(p[1:], n) {
			return true
		}
		return len(n) > 0 && compiledSegments(p, n[1:])
	}
	return len(n) > 0 && p[0].match(n[0]) && compiledSegments(p[1:], n[1:])
}

func readIgnores(dir string, inherited []ignoreRule) []ignoreRule {
	rules := append([]ignoreRule(nil), inherited...)
	for _, name := range []string{".gitignore", ".ignore", ".rgignore"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, "\r ")
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			rule := ignoreRule{base: dir, prefix: dir + string(filepath.Separator)}
			if strings.HasPrefix(line, "!") {
				rule.negate = true
				line = line[1:]
			}
			if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
				line = line[1:]
			}
			rule.directory = strings.HasSuffix(line, "/")
			rule.pattern = strings.TrimSuffix(line, "/")
			pattern := strings.TrimPrefix(filepath.ToSlash(rule.pattern), "./")
			anchored := strings.HasPrefix(pattern, "/")
			pattern = strings.TrimPrefix(pattern, "/")
			rule.simple = !anchored && !strings.Contains(pattern, "/")
			if rule.simple {
				rule.name = compileGlobPart(pattern)
			} else {
				for _, part := range strings.Split(pattern, "/") {
					rule.segments = append(rule.segments, compileGlobPart(part))
				}
			}
			rules = append(rules, rule)
		}
	}
	return rules
}

func isIgnored(filename, name string, directory bool, rules []ignoreRule) bool {
	ignored := false
	base, segments, relOK := "", []string(nil), false
	for _, rule := range rules {
		if rule.directory && !directory || rule.negate != ignored {
			continue
		}
		var ok bool
		if rule.simple {
			ok = rule.name.match(name)
		} else {
			if segments == nil || rule.base != base {
				base = rule.base
				rel, found := strings.CutPrefix(filename, rule.prefix)
				relOK = true
				if !found {
					var err error
					rel, err = filepath.Rel(rule.base, filename)
					relOK = err == nil
				}
				segments = strings.Split(filepath.ToSlash(rel), "/")
			}
			ok = relOK && compiledSegments(rule.segments, segments)
		}
		if ok {
			ignored = !rule.negate
		}
	}
	return ignored
}

type compiledGlob struct {
	simple   bool
	name     globPart
	segments []globPart
}

func compileGlob(pattern string) compiledGlob {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	anchored := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if !anchored && !strings.Contains(pattern, "/") {
		return compiledGlob{simple: true, name: compileGlobPart(pattern)}
	}
	parts := strings.Split(pattern, "/")
	segs := make([]globPart, len(parts))
	for i, p := range parts {
		segs[i] = compileGlobPart(p)
	}
	return compiledGlob{segments: segs}
}

func (cg compiledGlob) match(rel string) bool {
	if cg.simple {
		return cg.name.match(path.Base(rel))
	}
	return compiledSegments(cg.segments, strings.Split(rel, "/"))
}

type pathFilter struct {
	hasInclude  bool
	includes    []compiledGlob
	excludes    []compiledGlob
	dirExcluded map[string]bool
}

func compilePathFilter(options Options) *pathFilter {
	pf := &pathFilter{}
	if strings.TrimSpace(options.Include) != "" {
		pf.hasInclude = true
		for _, g := range strings.Split(options.Include, ",") {
			if g = strings.TrimSpace(g); g != "" {
				pf.includes = append(pf.includes, compileGlob(g))
			}
		}
	}
	if strings.TrimSpace(options.Exclude) != "" {
		for _, g := range strings.Split(options.Exclude, ",") {
			if g = strings.TrimSpace(g); g != "" {
				pf.excludes = append(pf.excludes, compileGlob(strings.TrimSuffix(g, "/")))
			}
		}
		if len(pf.excludes) > 0 {
			pf.dirExcluded = make(map[string]bool)
		}
	}
	return pf
}

func (pf *pathFilter) active() bool {
	return pf != nil && (pf.hasInclude || len(pf.excludes) > 0)
}

func (pf *pathFilter) isDirExcluded(dir string) bool {
	if dir == "." || dir == "/" || dir == "" {
		return false
	}
	if ex, ok := pf.dirExcluded[dir]; ok {
		return ex
	}
	ex := false
	for _, cg := range pf.excludes {
		if cg.match(dir) {
			ex = true
			break
		}
	}
	if !ex {
		parent := path.Dir(dir)
		if parent != dir {
			ex = pf.isDirExcluded(parent)
		}
	}
	pf.dirExcluded[dir] = ex
	return ex
}

func (pf *pathFilter) allows(rel string) bool {
	if pf == nil {
		return true
	}
	slash := filepath.ToSlash(rel)
	if pf.hasInclude {
		included := false
		for _, cg := range pf.includes {
			if cg.match(slash) {
				included = true
				break
			}
		}
		if !included {
			return false
		}
	}
	if len(pf.excludes) > 0 {
		for _, cg := range pf.excludes {
			if cg.match(slash) {
				return false
			}
		}
		if pf.isDirExcluded(path.Dir(slash)) {
			return false
		}
	}
	return true
}

// PathAllowed checks Include/Exclude globs for a workspace-relative path.
func PathAllowed(rel string, options Options) bool {
	included := strings.TrimSpace(options.Include) == ""
	for _, g := range strings.Split(options.Include, ",") {
		if g = strings.TrimSpace(g); g != "" && MatchGlob(g, rel) {
			included = true
		}
	}
	if !included {
		return false
	}
	for _, g := range strings.Split(options.Exclude, ",") {
		if g = strings.TrimSpace(g); g != "" && MatchGlob(strings.TrimSuffix(g, "/"), rel) {
			return false
		}
		for dir := path.Dir(filepath.ToSlash(rel)); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if g != "" && MatchGlob(strings.TrimSuffix(g, "/"), dir) {
				return false
			}
		}
	}
	return true
}

func patternString(query string, options Options) string {
	pattern := query
	if !options.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !options.Case && (options.IgnoreCase || strings.IndexFunc(query, unicode.IsUpper) < 0) {
		pattern = "(?i)" + pattern
	}
	return pattern
}

// CompilePattern builds the Go regexp matching query under options.
func CompilePattern(query string, options Options) (*regexp.Regexp, error) {
	return regexp.Compile(patternString(query, options))
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r) || r == '\u200c' || r == '\u200d'
}

// WholeWord reports whether line[start:end] sits on Unicode word boundaries.
func WholeWord(line string, start, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(line[:start])
	after, _ := utf8.DecodeRuneInString(line[end:])
	return (start == 0 || !wordRune(before)) && (end == len(line) || !wordRune(after))
}

type searchJob struct {
	filename string
	err      error
	done     chan searchFileResult
}

type searchFileResult struct {
	hits []Hit
	err  error
}

// Builtin walks root depth-first in directory order, scanning files on several
// workers and committing results strictly in walk order.
func Builtin(ctx context.Context, root, query string, options Options, publish func([]Hit)) ([]Hit, bool, error) {
	return BuiltinWithCache(ctx, root, query, options, CacheFromContext(ctx), publish)
}

var errTreeTooLarge = errors.New("workspace file count exceeds search cache limit")

// walkSearchFiles collects non-hidden regular files under root in deterministic
// walk order while honoring nested .gitignore/.ignore/.rgignore rules.
func walkSearchFiles(ctx context.Context, root string) ([]string, error) {
	return walkSearchFilesLimit(ctx, root, 0)
}

func walkSearchFilesBounded(ctx context.Context, root string) ([]string, error) {
	return walkSearchFilesLimit(ctx, root, maxCachedTreeEntries)
}

func walkSearchFilesLimit(ctx context.Context, root string, maxFiles int) ([]string, error) {
	var files []string
	var walk func(string, []ignoreRule) error
	walk = func(dir string, inherited []ignoreRule) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		rules := readIgnores(dir, inherited)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			filename := filepath.Join(dir, name)
			if isIgnored(filename, name, entry.IsDir(), rules) {
				continue
			}
			if entry.IsDir() {
				if err := walk(filename, rules); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			files = append(files, filename)
			if maxFiles > 0 && len(files) > maxFiles {
				return errTreeTooLarge
			}
		}
		return nil
	}
	if err := walk(root, nil); err != nil {
		return nil, err
	}
	return files, nil
}

// BuiltinWithCache executes the pure-Go search engine using cache when non-nil
// and enabled, accelerating repeated searches with in-memory tree & file bytes.
func BuiltinWithCache(ctx context.Context, root, query string, options Options, cache *WorkspaceCache, publish func([]Hit)) ([]Hit, bool, error) {
	pattern, err := CompilePattern(query, options)
	if err != nil {
		return nil, false, err
	}
	prefilter := newPrefilter(query, options, pattern)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Fast cached-tree path when an active recursive watcher backs root.
	if cache != nil && cache.Enabled() && cache.HasActiveWatcher(root) {
		files, err := cache.getOrBuildTreeShared(ctx, root, false, walkSearchFilesBounded)
		if err == nil {
			return searchFileListWithCache(ctx, root, files, pattern, prefilter, options, cache, publish)
		}
		if !errors.Is(err, errTreeTooLarge) {
			return nil, false, err
		}
	}

	workers := min(runtime.GOMAXPROCS(0), 8)
	jobs := make(chan searchJob, 4*workers)
	ordered := make(chan searchJob, 4*workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				var r searchFileResult
				count := 0
				r.err = scanFileWithCache(ctx, job.filename, pattern, prefilter, options.Word, cache, func(hit Hit) bool {
					if options.FilesOnly {
						r.hits = append(r.hits, Hit{Path: hit.Path, Count: 1})
						return false
					}
					if options.CountOnly {
						count++
						return true
					}
					r.hits = append(r.hits, hit)
					return len(r.hits) < Limit
				})
				if options.CountOnly && count > 0 {
					r.hits = []Hit{{Path: job.filename, Count: count}}
				}
				job.done <- r
			}
		}()
	}
	go func() {
		defer close(ordered)
		defer close(jobs)
		submit := func(job searchJob) bool {
			job.done = make(chan searchFileResult, 1)
			if job.err != nil {
				job.done <- searchFileResult{err: job.err}
			} else {
				select {
				case jobs <- job:
				case <-ctx.Done():
					return false
				}
			}
			select {
			case ordered <- job:
				return true
			case <-ctx.Done():
				return false
			}
		}
		pf := compilePathFilter(options)
		filterActive := pf.active()
		var walk func(string, []ignoreRule) bool
		walk = func(dir string, inherited []ignoreRule) bool {
			if ctx.Err() != nil {
				return false
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				submit(searchJob{err: err})
				return false
			}
			rules := readIgnores(dir, inherited)
			for _, entry := range entries {
				if ctx.Err() != nil {
					return false
				}
				name := entry.Name()
				if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				filename := filepath.Join(dir, name)
				if isIgnored(filename, name, entry.IsDir(), rules) {
					continue
				}
				if entry.IsDir() {
					if !walk(filename, rules) {
						return false
					}
					continue
				}
				if !entry.Type().IsRegular() {
					continue
				}
				if filterActive {
					rel, _ := filepath.Rel(root, filename)
					if !pf.allows(rel) {
						continue
					}
				}
				if !submit(searchJob{filename: filename}) {
					return false
				}
			}
			return true
		}
		walk(root, nil)
	}()
	defer wg.Wait()
	var results []Hit
	lastPublish := time.Now()
	for job := range ordered {
		r := <-job.done
		for _, hit := range r.hits {
			results = append(results, hit)
			if publish != nil && (len(results)%64 == 0 || time.Since(lastPublish) > 100*time.Millisecond) {
				publish(append([]Hit(nil), results...))
				lastPublish = time.Now()
			}
			if len(results) >= Limit {
				cancel()
				return results, true, nil
			}
		}
		if r.err != nil {
			cancel()
			return results, false, r.err
		}
	}
	return results, false, ctx.Err()
}
