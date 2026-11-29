package maintenance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// Contrib is how one app's patches go upstream: the forge upstream lives
// on, the operator's fork there, and a token that may push to the fork and
// open pull requests. The token is a vault secret; the view says only
// whether it is set.
type Contrib struct {
	Forge    string `json:"forge" ts:"\"github\" | \"gitea\""`
	APIBase  string `json:"apiBase"`
	Upstream string `json:"upstream"` // owner/name of the repository fog builds from
	Fork     string `json:"fork"`     // owner/name of the operator's fork
	PushURL  string `json:"pushUrl"`  // https clone URL of the fork
	// User is the account the token belongs to, for git's basic auth;
	// GitHub ignores it.
	User     string `json:"user,omitempty"`
	TokenSet bool   `json:"tokenSet"`
	// Guessed says nothing is saved: these are fog's reading of the repo URL.
	Guessed bool `json:"guessed,omitempty"`
}

// ContribUpdate replaces an app's contribution settings; a nil Token keeps
// the stored one, "" removes it.
type ContribUpdate struct {
	Forge    string  `json:"forge"`
	APIBase  string  `json:"apiBase"`
	Upstream string  `json:"upstream"`
	Fork     string  `json:"fork"`
	PushURL  string  `json:"pushUrl"`
	User     string  `json:"user,omitempty"`
	Token    *string `json:"token,omitempty"`
}

const secretContrib = "_maintenance_contrib"

type storedContrib struct {
	Contrib
	Token string `json:"token,omitempty"`
}

var (
	ownerRepoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	// repoPathRE reads host and owner/name out of a clone URL, ssh or http.
	repoPathRE = regexp.MustCompile(`^(?:[a-z+]+://)?(?:[^@/]+@)?([^/:]+)(?::\d+)?[:/](.+?)(?:\.git)?/?$`)
)

// guessContrib reads a repository URL the way an operator would fill the
// form in: the forge from the host, the API beside it, and a fork of the
// same name under an owner left for them to name.
func guessContrib(repo string) Contrib {
	c := Contrib{Forge: "gitea", Guessed: true}
	m := repoPathRE.FindStringSubmatch(strings.TrimSpace(repo))
	if m == nil {
		return c
	}
	host, path := m[1], m[2]
	c.Upstream = path
	if strings.EqualFold(host, "github.com") {
		c.Forge, c.APIBase = "github", "https://api.github.com"
	} else {
		c.APIBase = "https://" + host + "/api/v1"
	}
	return c
}

func (c Config) loadContrib(appID int64, repo string) (storedContrib, error) {
	raw, err := c.secrets().Get(appID, secretContrib)
	if errors.Is(err, store.ErrNotFound) {
		return storedContrib{Contrib: guessContrib(repo)}, nil
	}
	if err != nil {
		return storedContrib{}, err
	}
	var s storedContrib
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return storedContrib{}, err
	}
	s.TokenSet = s.Token != ""
	s.Guessed = false
	return s, nil
}

// LoadContrib is an app's contribution settings, guessed from its repo URL
// until the operator saves some.
func (c Config) LoadContrib(appID int64, repo string) (Contrib, error) {
	s, err := c.loadContrib(appID, repo)
	return s.Contrib, err
}

// SaveContrib checks and stores an app's contribution settings.
func (c Config) SaveContrib(appID int64, repo string, u ContribUpdate) (Contrib, error) {
	if u.Forge != "github" && u.Forge != "gitea" {
		return Contrib{}, errors.New("the forge is github or gitea")
	}
	for name, v := range map[string]string{"upstream": u.Upstream, "fork": u.Fork} {
		if !ownerRepoRE.MatchString(v) {
			return Contrib{}, fmt.Errorf("%s is owner/name", name)
		}
	}
	for name, v := range map[string]string{"API address": u.APIBase, "fork's push URL": u.PushURL} {
		p, err := url.Parse(v)
		if err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.Host == "" || p.User != nil {
			return Contrib{}, fmt.Errorf("the %s is an http(s) URL with no credentials in it", name)
		}
	}
	old, err := c.loadContrib(appID, repo)
	if err != nil {
		return Contrib{}, err
	}
	s := storedContrib{Contrib: Contrib{Forge: u.Forge, APIBase: strings.TrimRight(u.APIBase, "/"), Upstream: u.Upstream,
		Fork: u.Fork, PushURL: u.PushURL, User: strings.TrimSpace(u.User)}, Token: old.Token}
	if u.Token != nil {
		s.Token = strings.TrimSpace(*u.Token)
	}
	b, _ := json.Marshal(s)
	if err := c.secrets().Put(appID, secretContrib, string(b)); err != nil {
		return Contrib{}, err
	}
	s.TokenSet = s.Token != ""
	return s.Contrib, nil
}

// Proposal is a patch on its way upstream.
type Proposal struct {
	URL    string `json:"url"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

// Upstreamer opens pull requests; HTTP stands in for tests.
type Upstreamer struct {
	Config Config
	HTTP   *http.Client
}

// Propose sends one patch upstream: isolated onto upstream's head without
// fog's trailers, pushed to the operator's fork, a pull request opened
// against upstream's branch, and the patch marked proposed with its URL.
// Once upstream merges it, the next restack drops it on its own.
func (u Upstreamer) Propose(ctx context.Context, b *build.Builder, app *store.App, spec *apps.AppSpec, sha, actor string) (*Proposal, error) {
	if spec.Source.Type != "git" {
		return nil, ErrNotGit
	}
	s, err := u.Config.loadContrib(app.ID, spec.Source.Repo)
	if err != nil {
		return nil, err
	}
	if s.Guessed || s.Token == "" || s.Fork == "" || s.PushURL == "" {
		return nil, errors.New("set up where this app's patches go upstream first: the fork and a token")
	}
	defer b.Downstream.Lock(app.Name)()
	r := b.Downstream.Get(app.Name)
	if r == nil {
		return nil, errors.New(app.Name + " has no local patches")
	}
	branch := spec.Source.BranchOrDefault()
	onto := r.Upstream(ctx, branch)
	if onto == "" {
		return nil, errors.New("fog hasn't fetched upstream yet; fetch it from Maintenance first")
	}
	var patch *downstream.Patch
	all, err := r.Patches(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if strings.HasPrefix(all[i].SHA, sha) {
			patch = &all[i]
		}
	}
	if patch == nil {
		return nil, fmt.Errorf("%.12s is not one of %s's patches", sha, app.Name)
	}
	if patch.Status == downstream.StatusLocalOnly {
		return nil, errors.New("this patch is marked local-only")
	}
	commit, err := r.Isolate(ctx, patch.SHA, onto)
	if err != nil {
		return nil, err
	}
	out := &Proposal{Commit: commit, Branch: "fog/" + slug(patch.Subject, patch.SHA)}
	user := s.User
	if s.Forge == "github" || user == "" {
		user = "x-access-token"
	}
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + s.Token))
	if err := r.Push(ctx, s.PushURL, commit, out.Branch, "-c", "http.extraHeader=Authorization: Basic "+auth); err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), s.Token, "…"))
	}
	desc := ""
	if full, err := r.Show(ctx, commit); err == nil {
		desc = messageBody(full)
	}
	prURL, err := u.openPR(ctx, s, patch.Subject, desc, strings.SplitN(s.Fork, "/", 2)[0]+":"+out.Branch, branch)
	if err != nil {
		return nil, err
	}
	out.URL = prURL
	if err := r.SetStatus(ctx, patch.SHA, downstream.StatusProposed+" "+prURL); err != nil {
		return out, fmt.Errorf("the pull request is open at %s, but marking the patch failed: %w", prURL, err)
	}
	u.Config.Store.Audit(actor, "maintenance.patch.propose", app.Name, store.AuditDetail(map[string]any{"patch": patch.SHA, "url": prURL}))
	return out, nil
}

// openPR opens the pull request on the forge's API and returns its page.
func (u Upstreamer) openPR(ctx context.Context, s storedContrib, title, body, head, base string) (string, error) {
	endpoint := s.APIBase + "/repos/" + s.Upstream + "/pulls"
	payload, _ := json.Marshal(map[string]string{"title": title, "body": body + "\n\n(Sent from a Fog server's Maintenance page.)", "head": head, "base": base})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if s.Forge == "github" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	} else {
		req.Header.Set("Authorization", "token "+s.Token)
	}
	client := u.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("opening the pull request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(raw, &e)
		return "", fmt.Errorf("the forge refused the pull request (%s): %s", resp.Status, e.Message)
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &pr); err != nil || pr.HTMLURL == "" {
		return "", errors.New("the forge opened something, but didn't say where")
	}
	return pr.HTMLURL, nil
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

func slug(subject, sha string) string {
	s := strings.Trim(slugRE.ReplaceAllString(strings.ToLower(subject), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s + "-" + sha[:8]
}

// messageBody is the body of a commit as git show --format=fuller prints
// it: the indented lines after the subject, up to the stat.
func messageBody(show string) string {
	var lines []string
	inMsg, seenSubject := false, false
	for _, line := range strings.Split(show, "\n") {
		if !inMsg {
			if line == "" {
				inMsg = true
			}
			continue
		}
		if !strings.HasPrefix(line, "    ") && line != "" {
			break
		}
		if !seenSubject {
			seenSubject = true
			continue
		}
		lines = append(lines, strings.TrimPrefix(line, "    "))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
