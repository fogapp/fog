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
// whether it is set. The fork may be left out: the first proposal then
// finds or makes one in the token's account and records it here.
type Contrib struct {
	Forge    string `json:"forge" ts:"\"github\" | \"gitea\""`
	APIBase  string `json:"apiBase"`
	Upstream string `json:"upstream"` // owner/name of the repository fog builds from
	Fork     string `json:"fork"`     // owner/name of the operator's fork; "" until fog makes one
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
	// No fork named is fog's to find or make; a fork named comes with its
	// push URL.
	u.Fork, u.PushURL = strings.TrimSpace(u.Fork), strings.TrimSpace(u.PushURL)
	names := map[string]string{"upstream": u.Upstream}
	urls := map[string]string{"API address": u.APIBase}
	if u.Fork != "" || u.PushURL != "" {
		names["fork"], urls["fork's push URL"] = u.Fork, u.PushURL
	}
	for name, v := range names {
		if !ownerRepoRE.MatchString(v) {
			return Contrib{}, fmt.Errorf("%s is owner/name", name)
		}
	}
	for name, v := range urls {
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
	if err := c.storeContrib(appID, s); err != nil {
		return Contrib{}, err
	}
	s.TokenSet = s.Token != ""
	return s.Contrib, nil
}

func (c Config) storeContrib(appID int64, s storedContrib) error {
	s.TokenSet, s.Guessed = false, false
	b, _ := json.Marshal(s)
	return c.secrets().Put(appID, secretContrib, string(b))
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

// forkSettle is how long a push waits before trying again on a fork the
// forge has only just been asked for: GitHub answers before the copy exists.
var forkSettle = 3 * time.Second

// Propose sends one patch upstream: isolated onto upstream's head without
// fog's trailers, pushed to the operator's fork (found or made on the forge
// if none is named yet), a pull request opened against upstream's branch,
// and the patch marked proposed with its URL. Once upstream merges it, the
// next restack drops it on its own.
func (u Upstreamer) Propose(ctx context.Context, b *build.Builder, app *store.App, spec *apps.AppSpec, sha, actor string) (*Proposal, error) {
	if spec.Source.Type != "git" {
		return nil, ErrNotGit
	}
	s, err := u.Config.loadContrib(app.ID, spec.Source.Repo)
	if err != nil {
		return nil, err
	}
	if s.Guessed || s.Token == "" {
		return nil, errors.New("set up where this app's patches go upstream first: it needs an access token")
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
	fresh := false
	if s.Fork == "" || s.PushURL == "" {
		if err := u.findFork(ctx, &s); err != nil {
			return nil, err
		}
		if err := u.Config.storeContrib(app.ID, s); err != nil {
			return nil, err
		}
		fresh = true
		u.Config.Store.Audit(actor, "maintenance.upstream.fork", app.Name, store.AuditDetail(map[string]any{"fork": s.Fork}))
	}
	user := s.User
	if s.Forge == "github" || user == "" {
		user = "x-access-token"
	}
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + s.Token))
	for try := 0; ; try++ {
		err = r.Push(ctx, s.PushURL, commit, out.Branch, "-c", "http.extraHeader=Authorization: Basic "+auth)
		if err == nil {
			break
		}
		if !fresh || try == 5 {
			return nil, errors.New(strings.ReplaceAll(err.Error(), s.Token, "…"))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(forkSettle):
		}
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

// forgeRepo is what a forge says about a repository, as far as fog reads it.
type forgeRepo struct {
	FullName string `json:"full_name"`
	CloneURL string `json:"clone_url"`
	Fork     bool   `json:"fork"`
	Owner    struct {
		Login string `json:"login"`
	} `json:"owner"`
	Parent *struct {
		FullName string `json:"full_name"`
	} `json:"parent"`
}

// findFork fills in where the patch is pushed when the operator named no
// fork: the token's account is asked to fork upstream, which on GitHub also
// answers with a fork it already has. When the forge says no, the reason is
// usually one fog can work with: the account already holds the fork
// (Gitea refuses a second), or upstream is the account's own repository,
// and then the branch goes to upstream itself.
func (u Upstreamer) findFork(ctx context.Context, s *storedContrib) error {
	use := func(r forgeRepo) error {
		if !ownerRepoRE.MatchString(r.FullName) || r.CloneURL == "" {
			return errors.New("the forge didn't say where the fork is; name it in this app's upstream settings")
		}
		s.Fork, s.PushURL = r.FullName, r.CloneURL
		if s.User == "" {
			s.User = r.Owner.Login
		}
		return nil
	}
	var made forgeRepo
	forkErr := u.call(ctx, *s, http.MethodPost, "/repos/"+s.Upstream+"/forks", map[string]string{}, &made)
	if forkErr == nil {
		return use(made)
	}
	refused := fmt.Errorf("the forge wouldn't fork %s for you (%w). Check that the token may create repositories, or name a fork of your own in this app's upstream settings", s.Upstream, forkErr)
	var me struct {
		Login string `json:"login"`
	}
	if err := u.call(ctx, *s, http.MethodGet, "/user", nil, &me); err != nil || me.Login == "" {
		return refused
	}
	owner, name, _ := strings.Cut(s.Upstream, "/")
	var have forgeRepo
	if strings.EqualFold(me.Login, owner) {
		// Their own repository: there is nothing to fork.
		if err := u.call(ctx, *s, http.MethodGet, "/repos/"+s.Upstream, nil, &have); err != nil {
			return refused
		}
		return use(have)
	}
	if err := u.call(ctx, *s, http.MethodGet, "/repos/"+me.Login+"/"+name, nil, &have); err != nil {
		return refused
	}
	if !have.Fork || have.Parent == nil || !strings.EqualFold(have.Parent.FullName, s.Upstream) {
		return fmt.Errorf("%s already exists and isn't a fork of %s, so fog can't make one beside it; fork %s under another name and name it in this app's upstream settings", have.FullName, s.Upstream, s.Upstream)
	}
	return use(have)
}

// openPR opens the pull request on the forge's API and returns its page.
func (u Upstreamer) openPR(ctx context.Context, s storedContrib, title, body, head, base string) (string, error) {
	var pr struct {
		HTMLURL string `json:"html_url"`
	}
	payload := map[string]string{"title": title, "body": body + "\n\n(Sent from a Fog server's Maintenance page.)", "head": head, "base": base}
	if err := u.call(ctx, s, http.MethodPost, "/repos/"+s.Upstream+"/pulls", payload, &pr); err != nil {
		return "", fmt.Errorf("the forge refused the pull request (%w)", err)
	}
	if pr.HTMLURL == "" {
		return "", errors.New("the forge opened something, but didn't say where")
	}
	return pr.HTMLURL, nil
}

// call makes one request of the forge's API as the token's account and
// reads the answer into out. A refusal comes back as the forge's status and
// its own words.
func (u Upstreamer) call(ctx context.Context, s storedContrib, method, path string, payload, out any) error {
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.APIBase+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
		return fmt.Errorf("reaching the forge: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(raw, &e)
		return fmt.Errorf("%s: %s", resp.Status, e.Message)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("the forge's answer couldn't be read")
	}
	return nil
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
