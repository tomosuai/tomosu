package ui

// Scans run in the background so the page can show their progress in a
// small window (bottom right) instead of waiting on one long request.

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// jobKeep is how long finished scans stay listed in the progress window.
const jobKeep = 10 * time.Minute

type scanJob struct {
	mu                       sync.Mutex
	id                       string
	repo, branch, visibility string
	stage                    string
	pct                      int
	done                     bool
	err                      string
	next                     string
	findings                 int
	started, ended           time.Time
}

// ScanJob is what the progress window shows.
type ScanJob struct {
	ID         string    `json:"id"`
	Repo       string    `json:"repo"`
	Branch     string    `json:"branch"`
	Visibility string    `json:"visibility,omitempty"`
	Stage      string    `json:"stage"`
	Pct        int       `json:"pct"`
	Done       bool      `json:"done"`
	Error      string    `json:"error,omitempty"`
	Next       string    `json:"next,omitempty"`
	Findings   int       `json:"findings"`
	Started    time.Time `json:"started"`
}

func (j *scanJob) view() ScanJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	return ScanJob{ID: j.id, Repo: j.repo, Branch: j.branch, Visibility: j.visibility, Stage: j.stage, Pct: j.pct, Done: j.done, Error: j.err, Next: j.next, Findings: j.findings, Started: j.started}
}

type scanJobs struct {
	mu sync.Mutex
	m  map[string]*scanJob
}

// start runs a scan in the background.
func (js *scanJobs) start(s *server, req ScanRequest) *scanJob {
	j := &scanJob{id: ghapp.NewState()[:12], repo: req.Repo, branch: req.Branch, visibility: req.Visibility, stage: "Starting", started: time.Now()}
	js.mu.Lock()
	if js.m == nil {
		js.m = map[string]*scanJob{}
	}
	for id, old := range js.m {
		if old.view().Done && time.Since(old.ended) > jobKeep {
			delete(js.m, id)
		}
	}
	js.m[j.id] = j
	js.mu.Unlock()
	req.Progress = func(stage string, pct int) {
		j.mu.Lock()
		if pct > j.pct { // never goes backwards
			j.pct = pct
		}
		j.stage = stage
		j.mu.Unlock()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		defer cancel()
		sc, err := s.cfg.Branches.Scan(ctx, req)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.done, j.ended = true, time.Now()
		if err != nil {
			j.err, j.stage = "The scan did not finish: "+err.Error(), "Failed"
			return
		}
		j.pct, j.stage, j.findings, j.next = 100, "Done", len(sc.Findings), scanDoneURL(sc)
		go s.event("scan", req.By, "scanned "+req.Repo+" at "+req.Branch)
	}()
	return j
}

func (js *scanJobs) list() []ScanJob {
	js.mu.Lock()
	defer js.mu.Unlock()
	var out []ScanJob
	for _, j := range js.m {
		v := j.view()
		if v.Done && time.Since(j.ended) > jobKeep {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Started.After(out[b].Started) })
	return out
}

func (js *scanJobs) get(id string) (ScanJob, bool) {
	js.mu.Lock()
	j, ok := js.m[id]
	js.mu.Unlock()
	if !ok {
		return ScanJob{}, false
	}
	return j.view(), true
}

func (s *server) apiScanJobs(w http.ResponseWriter, r *http.Request) {
	jobs := s.jobs.list()
	if jobs == nil {
		jobs = []ScanJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *server) apiScanJob(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobs.get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such scan"})
		return
	}
	writeJSON(w, http.StatusOK, j)
}
