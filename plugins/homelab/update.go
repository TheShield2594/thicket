package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Safe updates. docker_updates finds containers whose tag has a newer
// image, docker_update_plan says what would change, and
// docker_container_update does it: pull, put the old container aside,
// start the same container on the new image, watch it, and put the old
// one back if it doesn't stay up. The old container is only removed once
// the new one has proved itself. Volumes are never touched.

// oldSuffix names the old container while its replacement is on trial.
const oldSuffix = "-thicket-old"

type dockerImage struct {
	ID           string `json:"Id"`
	RepoDigests  []string
	Created      string
	Os           string
	Architecture string
	Variant      string
	Config       map[string]any
}

func (i dockerImage) labels() map[string]string {
	out := map[string]string{}
	if m, ok := i.Config["Labels"].(map[string]any); ok {
		for k, v := range m {
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}

func (i dockerImage) hasDigest(d string) bool {
	for _, r := range i.RepoDigests {
		if strings.HasSuffix(r, "@"+d) {
			return true
		}
	}
	return false
}

func (d *docker) image(ctx context.Context, ref string) (dockerImage, error) {
	var i dockerImage
	b, err := d.do(ctx, "GET", "/images/"+ref+"/json", nil)
	if err != nil {
		if strings.Contains(err.Error(), "(403)") {
			return i, fmt.Errorf("docker host %s doesn't let the plugin read images: set IMAGES=1 on its docker-socket-proxy", d.host.Name)
		}
		return i, err
	}
	err = decodeNumbers(b, &i)
	return i, err
}

// decodeNumbers keeps big numbers exact: a container's settings are sent
// back as they were read.
func decodeNumbers(b []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(out)
}

func (d *docker) send(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if d.apiKey != "" {
		req.Header.Set("X-API-Key", d.apiKey)
	}
	resp, err := d.slow().Do(req)
	if err != nil {
		return fmt.Errorf("docker host %s: %w", d.host.Name, scrubErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		var e struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		if e.Message == "" {
			e.Message = resp.Status
		}
		return fmt.Errorf("docker host %s: %s", d.host.Name, clip(e.Message, 300))
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	}
	return nil
}

// slow is the client without its short timeout: a stop or a pull takes
// as long as it takes, within the job's own limit.
func (d *docker) slow() *http.Client {
	c := *d.client
	c.Timeout = 0
	return &c
}

// pull fetches an image. Docker reports a failed pull inside a stream
// that began with 200 OK.
func (d *docker) pull(ctx context.Context, r imageRef) error {
	q := url.Values{"fromImage": {r.Name}, "tag": {r.Tag}}
	req, err := http.NewRequestWithContext(ctx, "POST", d.base+"/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if d.apiKey != "" {
		req.Header.Set("X-API-Key", d.apiKey)
	}
	resp, err := d.slow().Do(req)
	if err != nil {
		return scrubErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("docker host %s doesn't let the plugin pull images: set IMAGES=1 and POST=1 on its docker-socket-proxy", d.host.Name)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if err := dec.Decode(&m); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		if m.Error != "" {
			return errors.New(clip(m.Error, 300))
		}
		if resp.StatusCode >= 300 {
			return errors.New(clip(m.Message, 300))
		}
	}
	if resp.StatusCode >= 300 {
		return errors.New(resp.Status)
	}
	return nil
}

// --- what's out of date ---

type updateInfo struct {
	Host      string `json:"host"`
	Container string `json:"container"`
	Image     string `json:"image"`
	Digest    string `json:"new_digest,omitempty"`
	Note      string `json:"note,omitempty"`
}

// updates compares every container's image with its registry.
func (l *lab) updates(ctx context.Context, host string) (available, unchecked []updateInfo, current int, err error) {
	ds, err := l.dockers(ctx)
	if err != nil && len(ds) == 0 {
		return nil, nil, 0, err
	}
	available, unchecked = []updateInfo{}, []updateInfo{}
	for _, d := range ds {
		if host != "" && !strings.EqualFold(host, d.host.Name) {
			continue
		}
		cs, err := d.containers(ctx)
		if err != nil {
			unchecked = append(unchecked, updateInfo{Host: d.host.Name, Note: err.Error()})
			continue
		}
		type look struct {
			digest, note string
			current      bool
		}
		seen := map[string]look{} // several containers often share an image
		for _, c := range cs {
			if c.Ignored || c.State != "running" {
				continue
			}
			key := c.Image + "\x00" + c.imageID
			r, ok := seen[key]
			if !ok {
				r.digest, r.current, err = l.newer(ctx, d, c.Image, c.imageID)
				if err != nil {
					r.note = err.Error()
				}
				seen[key] = r
			}
			u := updateInfo{Host: c.Host, Container: c.Name, Image: c.Image, Digest: r.digest, Note: r.note}
			switch {
			case r.note != "":
				unchecked = append(unchecked, u)
			case r.current:
				current++
			default:
				available = append(available, u)
			}
		}
	}
	return available, unchecked, current, nil
}

// newer is what the image's tag points at now, and whether the running
// image is already that.
func (l *lab) newer(ctx context.Context, d *docker, image, id string) (digest string, current bool, err error) {
	ref, err := parseImage(image)
	if err != nil {
		return "", false, err
	}
	have, err := d.image(ctx, id)
	if err != nil {
		return "", false, err
	}
	if len(have.RepoDigests) == 0 {
		return "", false, errors.New("it was built on the host, not pulled")
	}
	digest, err = l.images.digest(ctx, ref, false)
	if err != nil {
		return "", false, err
	}
	return digest, have.hasDigest(digest), nil
}

// databases are images whose data format can change with an update, so
// that going back to the old image isn't enough.
var databases = []string{"postgres", "mysql", "mariadb", "mongo", "redis", "valkey", "influxdb", "elasticsearch", "opensearch", "clickhouse", "timescale", "pgvector", "couchdb", "meilisearch", "qdrant"}

func isDatabase(image string) bool {
	for _, n := range databases {
		if strings.Contains(strings.ToLower(image), n) {
			return true
		}
	}
	return false
}

// freshBackup is how recent a known backup must be to update without the
// person vouching for one.
const freshBackup = 48 * time.Hour

// hostBackup is when the guest a Docker host runs on was last backed up.
func (l *lab) hostBackup(ctx context.Context, host string) (at time.Time, note string) {
	if l.proxmox == nil {
		return time.Time{}, "unknown: this Docker host's backups aren't visible to the plugin"
	}
	g, ok := l.guestOf(ctx, host)
	if !ok {
		return time.Time{}, "unknown: no Proxmox guest is known for this Docker host (HOMELAB_DEPENDS can say, e.g. docker:" + host + "=proxmox:guest:101)"
	}
	at, ok = l.proxmox.lastBackup(ctx, g)
	if !ok {
		return time.Time{}, fmt.Sprintf("no backup found for guest %d (%s)", g.VMID, g.Name)
	}
	return at, fmt.Sprintf("guest %d (%s) was last backed up %s", g.VMID, g.Name, at.UTC().Format(time.RFC3339))
}

// updatePlan is what an update of one container would do.
func (l *lab) updatePlan(ctx context.Context, d *docker, name string) (map[string]any, error) {
	c, err := d.full(ctx, name)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"container": c.name(), "host": d.host.Name, "image": c.image()}
	have, err := d.image(ctx, c.imageID())
	if err != nil {
		return nil, err
	}
	was := metaFrom(have.Created, have.labels())
	out["now"] = was
	if err := c.updatable(ctx, d); err != nil {
		out["can_update"], out["why_not"] = false, err.Error()
		return out, nil
	}
	ref, err := parseImage(c.image())
	if err != nil {
		out["can_update"], out["why_not"] = false, err.Error()
		return out, nil
	}
	digest, err := l.images.digest(ctx, ref, true)
	if err != nil {
		return nil, err
	}
	if have.hasDigest(digest) {
		out["up_to_date"] = true
		return out, nil
	}
	out["can_update"], out["new_digest"] = true, digest
	next, err := l.images.meta(ctx, ref, digest, have.Os, have.Architecture, have.Variant)
	if err != nil {
		out["new_note"] = err.Error()
	} else {
		out["new"] = next
	}
	if next.config == nil {
		out["changed_defaults_note"] = "the new image's defaults couldn't be read, so settings the container has from its image may change without being listed: tell the person before they decide"
	} else {
		if ch := c.changedDefaults(have.Config, next.config); len(ch) > 0 {
			out["changed_defaults"] = ch
			out["changed_defaults_note"] = "the image's own defaults for these change, and the container follows them. Docker doesn't record whether the person set the same value themselves: tell them, and if they need the old value, it has to be changed in the compose file or stack instead"
		}
	}
	source := next.Source
	if source == "" {
		source = was.Source
	}
	if rs, err := l.images.releases(ctx, source, was.Created); err != nil {
		out["release_notes_note"] = err.Error()
	} else {
		out["release_notes"] = rs
	}
	at, note := l.hostBackup(ctx, d.host.Name)
	out["backup"] = note
	out["backup_is_recent"] = time.Since(at) < freshBackup
	if isDatabase(c.image()) {
		out["warning"] = "this is a database: a new version can change its files so the old one can't read them. Rolling back the image wouldn't undo that; only a backup would"
	}
	if c.health() == nil {
		out["health_note"] = "it has no health check, so the update can only check that it stays running for a minute"
	}
	return out, nil
}

// --- one container, as Docker describes it ---

type rawContainer map[string]any

func (d *docker) full(ctx context.Context, name string) (rawContainer, error) {
	b, err := d.do(ctx, "GET", "/containers/"+url.PathEscape(name)+"/json", nil)
	if err != nil {
		return nil, err
	}
	var c rawContainer
	err = decodeNumbers(b, &c)
	return c, err
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func list(v any) []any         { l, _ := v.([]any); return l }
func text(v any) string        { s, _ := v.(string); return s }

func (c rawContainer) id() string             { return text(c["Id"]) }
func (c rawContainer) name() string           { return strings.TrimPrefix(text(c["Name"]), "/") }
func (c rawContainer) imageID() string        { return text(c["Image"]) }
func (c rawContainer) config() map[string]any { return obj(c["Config"]) }
func (c rawContainer) host() map[string]any   { return obj(c["HostConfig"]) }
func (c rawContainer) image() string          { return text(c.config()["Image"]) }
func (c rawContainer) state() map[string]any  { return obj(c["State"]) }
func (c rawContainer) health() map[string]any { return obj(c.state()["Health"]) }
func (c rawContainer) running() bool          { b, _ := c.state()["Running"].(bool); return b }
func (c rawContainer) networks() map[string]any {
	return obj(obj(c["NetworkSettings"])["Networks"])
}

// updatable refuses what can't be recreated faithfully, or what this
// very update runs through.
func (c rawContainer) updatable(ctx context.Context, d *docker) error {
	labels := obj(c.config()["Labels"])
	img := strings.ToLower(c.image())
	host, _ := os.Hostname()
	switch {
	case !c.running():
		return errors.New("it isn't running, so there'd be no telling whether the update worked: start it first")
	case strings.HasSuffix(c.name(), oldSuffix):
		return errors.New("it's the old half of an interrupted update")
	case c.host()["AutoRemove"] == true:
		return errors.New("it's a throwaway container (--rm): Docker would delete it when it stops")
	case labels["com.docker.swarm.service.name"] != nil:
		return errors.New("it belongs to a Swarm service: update the service instead")
	case strings.HasPrefix(text(labels["com.docker.compose.project"]), "ix-"):
		return errors.New("it's a TrueNAS app: upgrade it in TrueNAS, which can roll it back too")
	case strings.Contains(img, "docker-socket-proxy"), strings.Contains(img, "portainer/"):
		return errors.New("the plugin reaches Docker through it: update it by hand")
	case strings.Contains(img, "thicket"), host != "" && strings.HasPrefix(c.id(), host):
		return errors.New("it's part of Thicket: update it with docker compose pull, thicket update and docker compose up -d")
	}
	if len(c.networks()) > 1 {
		var v struct {
			APIVersion string `json:"ApiVersion"`
		}
		_, err := d.do(ctx, "GET", "/version", &v)
		major, minor, _ := strings.Cut(v.APIVersion, ".")
		ma, _ := strconv.Atoi(major)
		mi, _ := strconv.Atoi(minor)
		if err != nil || ma < 1 || ma == 1 && mi < 44 {
			return errors.New("it's on several networks, which needs Docker 25 or later to recreate in one go")
		}
	}
	// Containers that share this one's network would lose it.
	var all []struct {
		Names      []string
		HostConfig struct{ NetworkMode string }
	}
	if _, err := d.do(ctx, "GET", "/containers/json?all=true", &all); err != nil {
		return err
	}
	for _, o := range all {
		if ref, ok := strings.CutPrefix(o.HostConfig.NetworkMode, "container:"); ok && len(o.Names) > 0 && (ref == c.id() || ref == c.name()) {
			return fmt.Errorf("%s uses its network, and would lose it: update both with docker compose", strings.TrimPrefix(o.Names[0], "/"))
		}
	}
	return nil
}

// changedDefaults lists the settings the container has from its image, as
// far as Docker can tell, that the new image sets differently.
func (c rawContainer) changedDefaults(old, next map[string]any) []string {
	out := []string{}
	show := func(v any) string {
		if v == nil || v == "" {
			return "nothing"
		}
		if s, ok := v.(string); ok {
			return s
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	add := func(what string, was, is any) {
		if a, b := show(was), show(is); a != b {
			a, b = fromChange(a, b, 120)
			out = append(out, what+": "+clip(a, 120)+" → "+clip(b, 120))
		}
	}
	cfg := c.config()
	same := func(k string) bool { return show(cfg[k]) == show(old[k]) } // unset can be "" or absent
	for _, k := range []string{"User", "WorkingDir", "Entrypoint", "Cmd", "StopSignal", "Healthcheck", "Shell"} {
		if same(k) && (k != "Cmd" || same("Entrypoint")) { // recreate keeps them together
			add(k, old[k], next[k])
		}
	}
	env := func(m map[string]any) map[string]any {
		vs := map[string]any{}
		for _, e := range list(m["Env"]) {
			k, v, _ := strings.Cut(text(e), "=")
			vs[k] = v
		}
		return vs
	}
	have, was, is := env(cfg), env(old), env(next)
	for _, k := range sortedAny(was) {
		if have[k] == was[k] {
			add(k, was[k], is[k])
		}
	}
	for _, k := range sortedAny(obj(old["ExposedPorts"])) {
		if _, still := obj(next["ExposedPorts"])[k]; !still {
			out = append(out, "port "+k+" is no longer one the image names")
		}
	}
	labels, was, is := obj(cfg["Labels"]), obj(old["Labels"]), obj(next["Labels"])
	for _, k := range sortedAny(was) {
		// These only describe the image, and change with every build.
		if strings.HasPrefix(k, "org.opencontainers.image.") || strings.HasPrefix(k, "org.label-schema.") {
			continue
		}
		if labels[k] == was[k] {
			add("label "+k, was[k], is[k])
		}
	}
	for _, k := range sortedAny(obj(old["Volumes"])) {
		if _, still := obj(next["Volumes"])[k]; !still {
			out = append(out, "volume "+k+" is no longer one the image names; the container keeps the one it has there")
		}
	}
	return out
}

// fromChange leaves out what two values start with alike, if either is
// longer than n and cutting it there would hide where they differ.
func fromChange(a, b string, n int) (string, string) {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	if max(len(a), len(b)) <= n || i <= n/4 {
		return a, b
	}
	i -= n / 4 // enough to see where it is
	for i > 0 && !utf8.RuneStart(a[i]) {
		i--
	}
	return "…" + a[i:], "…" + b[i:]
}

// recreate is the body that creates the same container on ref. Settings
// that only came from the old image are left out, so the new image's own
// apply: its new version variable, entrypoint and labels.
func (c rawContainer) recreate(old dockerImage, ref string) map[string]any {
	cfg := map[string]any{}
	for k, v := range c.config() {
		cfg[k] = v
	}
	cfg["Image"] = ref
	base := old.Config
	for _, k := range []string{"WorkingDir", "User", "StopSignal", "Healthcheck", "Shell", "OnBuild"} {
		if reflect.DeepEqual(cfg[k], base[k]) {
			delete(cfg, k)
		}
	}
	// Docker takes the image's Cmd only along with its Entrypoint.
	if reflect.DeepEqual(cfg["Entrypoint"], base["Entrypoint"]) {
		delete(cfg, "Entrypoint")
		if reflect.DeepEqual(cfg["Cmd"], base["Cmd"]) {
			delete(cfg, "Cmd")
		}
	}
	fromImage := map[string]bool{}
	for _, e := range list(base["Env"]) {
		fromImage[text(e)] = true
	}
	env := []any{}
	for _, e := range list(cfg["Env"]) {
		if !fromImage[text(e)] {
			env = append(env, e)
		}
	}
	cfg["Env"] = env
	for _, k := range []string{"Labels", "Volumes", "ExposedPorts"} {
		own, img := map[string]any{}, obj(base[k])
		for n, v := range obj(cfg[k]) {
			if iv, ok := img[n]; !ok || !reflect.DeepEqual(iv, v) {
				own[n] = v
			}
		}
		cfg[k] = own
	}
	short := c.id()[:min(12, len(c.id()))]
	if text(cfg["Hostname"]) == short {
		delete(cfg, "Hostname")
	}

	hc := map[string]any{}
	for k, v := range c.host() {
		hc[k] = v
	}
	mode := text(hc["NetworkMode"])
	shared := mode == "host" || strings.HasPrefix(mode, "container:")
	if shared {
		delete(cfg, "Hostname")
		delete(cfg, "Domainname")
	}
	if strings.HasPrefix(mode, "container:") {
		delete(cfg, "ExposedPorts")
	}
	hc["Binds"] = c.binds()
	if ls := list(hc["Links"]); len(ls) > 0 {
		var fixed []any
		for _, v := range ls { // "/db:/app/db" back to "db:db"
			from, alias, _ := strings.Cut(text(v), ":")
			fixed = append(fixed, strings.TrimPrefix(from, "/")+":"+alias[strings.LastIndex(alias, "/")+1:])
		}
		hc["Links"] = fixed
	}
	cfg["HostConfig"] = hc

	if !shared {
		mac := cfg["MacAddress"]
		delete(cfg, "MacAddress")
		eps := map[string]any{}
		for n, v := range c.networks() {
			ep := map[string]any{}
			for _, k := range []string{"IPAMConfig", "Links", "DriverOpts", "GwPriority"} {
				if x := obj(v)[k]; x != nil {
					ep[k] = x
				}
			}
			var aliases []any
			for _, a := range list(obj(v)["Aliases"]) {
				if text(a) != short {
					aliases = append(aliases, a)
				}
			}
			if aliases != nil {
				ep["Aliases"] = aliases
			}
			if text(mac) != "" && n == mode {
				ep["MacAddress"] = mac
			}
			eps[n] = ep
		}
		cfg["NetworkingConfig"] = map[string]any{"EndpointsConfig": eps}
	}
	return cfg
}

// binds is the container's binds plus its anonymous volumes by name, so
// the new container gets the same data rather than empty volumes.
func (c rawContainer) binds() []any {
	out := append([]any{}, list(c.host()["Binds"])...)
	placed := map[string]bool{}
	for _, b := range out {
		if p := strings.Split(text(b), ":"); len(p) > 1 {
			placed[p[1]] = true
		}
	}
	for _, m := range list(c.host()["Mounts"]) {
		placed[text(obj(m)["Target"])] = true
	}
	for _, v := range list(c["Mounts"]) {
		m := obj(v)
		dest, name := text(m["Destination"]), text(m["Name"])
		if text(m["Type"]) != "volume" || name == "" || placed[dest] {
			continue
		}
		b := name + ":" + dest
		if m["RW"] == false {
			b += ":ro"
		}
		out = append(out, b)
	}
	return out
}

// --- doing it ---

// updateTiming is how long an update watches the new container.
type updateTiming struct{ poll, steady, healthy time.Duration }

var defaultTiming = updateTiming{poll: 3 * time.Second, steady: time.Minute, healthy: 5 * time.Minute}

// startUpdate checks an update may go ahead and starts it.
func (l *lab) startUpdate(ctx context.Context, d *docker, name, digest string, vouched bool) (job, error) {
	if !strings.HasPrefix(digest, "sha256:") {
		return job{}, errors.New("digest is required: get new_digest from docker_update_plan, so what's installed is what was reviewed")
	}
	c, err := d.full(ctx, name)
	if err != nil {
		return job{}, err
	}
	if err := c.updatable(ctx, d); err != nil {
		return job{}, fmt.Errorf("can't update %s: %w", c.name(), err)
	}
	ref, err := parseImage(c.image())
	if err != nil {
		return job{}, fmt.Errorf("can't update %s: %w", c.name(), err)
	}
	if !vouched {
		if at, note := l.hostBackup(ctx, d.host.Name); time.Since(at) > freshBackup {
			return job{}, fmt.Errorf("no recent backup is known (%s). Ask the person whether its data is backed up or doesn't matter; if they say so, call this again with backup_ok true", note)
		}
	}
	return l.jobs.start("update", c.name()+" on "+d.host.Name, "docker:"+d.host.Name, func(ctx context.Context, log jobLog) (string, string) {
		return d.update(ctx, log, c, ref, digest, l.timing)
	})
}

func (d *docker) update(ctx context.Context, log jobLog, c rawContainer, ref imageRef, digest string, tm updateTiming) (string, string) {
	name := c.name()
	who := name + " on " + d.host.Name
	unchanged := func(what string, err error) (string, string) {
		log("%s: %v", what, err)
		return jobRolledBack, fmt.Sprintf("the update of %s didn't start (%s: %v); it still runs the old image", who, what, err)
	}
	old, err := d.image(ctx, c.imageID())
	if err != nil {
		return unchanged("reading the current image", err)
	}
	log("pulling %s", ref)
	if err := d.pull(ctx, ref); err != nil {
		return unchanged("pulling "+ref.String(), err)
	}
	img, err := d.image(ctx, ref.String())
	if err != nil {
		return unchanged("reading the new image", err)
	}
	if !img.hasDigest(digest) {
		return unchanged("checking the image", errors.New("the tag has moved since the plan: make a new plan"))
	}
	if img.ID == c.imageID() {
		return jobOK, who + " already runs this image"
	}
	body := c.recreate(old, ref.String())

	// From here on, every way out leaves one of the two running. The
	// rollback has its own time, so a job that ran out of it still ends well.
	created := ""
	rollback := func(why string) (string, string) {
		log("rolling back: %s", why)
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if created != "" {
			if tail, err := d.logs(rctx, created, 15, 0); err == nil && strings.TrimSpace(tail) != "" {
				log("the new container's last lines:\n%s", clip(tail[max(0, len(tail)-450):], 450))
			}
			if err := d.send(rctx, "DELETE", "/containers/"+created+"?force=true", nil, nil); err != nil {
				log("removing the new container: %v", err)
				// Two of them on the same data would be worse.
				_ = d.send(rctx, "POST", "/containers/"+created+"/stop", nil, nil)
			}
		}
		if err := d.send(rctx, "POST", "/containers/"+c.id()+"/rename?name="+url.QueryEscape(name), nil, nil); err != nil {
			log("renaming the old container back: %v", err) // it may never have been renamed
		}
		serr := d.send(rctx, "POST", "/containers/"+c.id()+"/start", nil, nil)
		names := ""
		if now, err := d.full(rctx, c.id()); err != nil || now.name() != name {
			is := name + oldSuffix
			if err == nil {
				is = now.name()
			}
			names = fmt.Sprintf("couldn't get its name back: it should be called %s now, and what's left of the new one may still be called %s. Remove that one and rename the old one", is, name)
		}
		if serr != nil {
			if names != "" {
				names = ". It also " + names
			}
			return jobFailed, fmt.Sprintf("the update of %s failed (%s) and the old container didn't start again: %v. It needs you now%s", who, why, serr, names)
		}
		log("the old container is running again")
		if names != "" {
			return jobFailed, fmt.Sprintf("the update of %s failed (%s). The old container runs again, but %s", who, why, names)
		}
		return jobRolledBack, fmt.Sprintf("the update of %s failed (%s), so it's back on the old image", who, why)
	}

	log("stopping the old container")
	if err := d.send(ctx, "POST", "/containers/"+c.id()+"/stop", nil, nil); err != nil {
		return rollback("the old container didn't stop: " + err.Error())
	}
	if err := d.send(ctx, "POST", "/containers/"+c.id()+"/rename?name="+url.QueryEscape(name+oldSuffix), nil, nil); err != nil {
		return rollback("the old container couldn't be put aside: " + err.Error())
	}
	var made struct {
		ID string `json:"Id"`
	}
	if err := d.send(ctx, "POST", "/containers/create?name="+url.QueryEscape(name), body, &made); err != nil {
		// The answer can get lost after Docker made it. Only one that was
		// never started and runs exactly this image is taken for ours.
		if x, ferr := d.full(context.WithoutCancel(ctx), name); ferr == nil && x.id() != c.id() && x.imageID() == img.ID && text(x.state()["Status"]) == "created" {
			created = x.id()
		}
		return rollback("the new container couldn't be created: " + err.Error())
	}
	created = made.ID
	// Created by its tag, so the next update can follow it. The tag may
	// have moved since the check above.
	if x, err := d.full(ctx, created); err != nil || x.imageID() != img.ID {
		return rollback("the new container isn't on the image that was reviewed")
	}
	log("starting it on the new image")
	if err := d.send(ctx, "POST", "/containers/"+created+"/start", nil, nil); err != nil {
		return rollback("the new container didn't start: " + err.Error())
	}
	if why := d.watch(ctx, created, tm); why != "" {
		return rollback(why)
	}
	log("it stayed up")
	summary := fmt.Sprintf("%s was updated (%s) and stayed up", who, ref)
	if err := d.send(ctx, "DELETE", "/containers/"+c.id(), nil, nil); err != nil {
		log("removing the old container: %v", err)
		summary += "; the old container " + name + oldSuffix + " couldn't be removed"
	}
	log("the old image is still on the host: %s", c.imageID())
	return jobOK, summary
}

// watch waits for a new container to prove itself: healthy if it has a
// health check, else running for a while without a restart. It returns
// what went wrong, or "".
func (d *docker) watch(ctx context.Context, id string, tm updateTiming) string {
	start := time.Now()
	misses := 0
	for {
		if !sleep(ctx, tm.poll) {
			return "it ran out of time"
		}
		c, err := d.full(ctx, id)
		if err != nil {
			if misses++; misses > 5 {
				return "its state couldn't be read: " + err.Error()
			}
			continue
		}
		misses = 0
		st := c.state()
		switch {
		case st["Restarting"] == true, fmt.Sprint(c["RestartCount"]) != "0" && c["RestartCount"] != nil:
			return fmt.Sprintf("it keeps restarting (exit code %v)", st["ExitCode"])
		case !c.running():
			return fmt.Sprintf("it stopped with exit code %v", st["ExitCode"])
		}
		up := time.Since(start)
		switch text(c.health()["Status"]) {
		case "healthy":
			return ""
		case "unhealthy":
			return "its health check fails"
		case "starting":
			if up > tm.healthy {
				return "its health check never passed"
			}
		default:
			if up > tm.steady {
				return ""
			}
		}
	}
}

func sortedAny(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
