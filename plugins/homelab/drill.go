package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Restore drills: a backup is only a hope until it has been restored. A
// drill restores a guest's newest backup to a new, spare id, cuts it off
// from the network and from the host's devices, boots it, checks it came
// up, and deletes it. The real guest is never touched.
//
// Safety rests on two rules. The copy is only started once its settings
// have been read back and show no network card, no passed-through device
// and no disk that isn't its own. And only the id this drill restored to,
// which Proxmox confirmed was free, is ever deleted.

type drillTiming struct{ poll, steady, boot, restore time.Duration }

var defaultDrill = drillTiming{poll: 3 * time.Second, steady: 45 * time.Second, boot: 4 * time.Minute, restore: 50 * time.Minute}

const drillName = "thicket-drill-"

// form sends a change to Proxmox and returns the task it started, if any.
func (p *proxmox) form(ctx context.Context, method, path string, v url.Values) (string, error) {
	full := path
	if len(v) > 0 && method == http.MethodDelete {
		full += "?" + v.Encode()
		v = nil
	}
	var out any
	if err := p.doBody(ctx, method, full, v, &out); err != nil {
		return "", err
	}
	return text(out), nil
}

// await waits for a Proxmox task to end well.
func (p *proxmox) await(ctx context.Context, node, upid string, poll, limit time.Duration) error {
	if !strings.HasPrefix(upid, "UPID:") {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	misses := 0
	for {
		var st struct {
			Status     string `json:"status"`
			ExitStatus string `json:"exitstatus"`
		}
		err := p.do(ctx, "GET", "/nodes/"+node+"/tasks/"+url.PathEscape(upid)+"/status", &st)
		switch {
		case ctx.Err() != nil:
			return errors.New("it took too long")
		case err != nil:
			if misses++; misses > 5 {
				return err
			}
		case st.Status == "stopped":
			if st.ExitStatus == "OK" || strings.HasPrefix(st.ExitStatus, "WARNINGS") {
				return nil
			}
			return errors.New(clip(st.ExitStatus, 300))
		default:
			misses = 0
		}
		if !sleep(ctx, poll) {
			return errors.New("it took too long")
		}
	}
}

func (l *lab) startDrill(ctx context.Context, ref string) (job, error) {
	p := l.proxmox
	g, err := p.findGuest(ctx, ref)
	if err != nil {
		return job{}, err
	}
	if !nodeNameRE.MatchString(g.Node) || g.Type != "qemu" && g.Type != "lxc" {
		return job{}, errors.New("proxmox returned an unexpected node or guest type")
	}
	if strings.HasPrefix(g.Name, drillName) {
		return job{}, errors.New("that's a leftover of an earlier drill, not a guest of yours")
	}
	store := l.cfg.DrillStorage
	if store == "" {
		return job{}, errors.New("HOMELAB_DRILL_STORAGE isn't set: the storage drills restore to, such as local-lvm")
	}
	bs, err := p.backupsOf(ctx, g)
	if err != nil {
		return job{}, fmt.Errorf("couldn't list its backups: %w", err)
	}
	if len(bs) == 0 {
		return job{}, fmt.Errorf("no backup of %d (%s) was found: either there is none, or the token may not see it (docs/homelab.md, Restore drills)", g.VMID, g.Name)
	}
	b := bs[0]
	// The copy is what the backup says, not what the guest is today.
	need, err := p.backupNeeds(ctx, g, b)
	if err != nil {
		return job{}, fmt.Errorf("couldn't read the settings in its backup, so what the copy needs isn't known: %w", err)
	}
	if err := p.roomFor(ctx, g.Node, store, need); err != nil {
		return job{}, err
	}
	return l.jobs.start("restore_drill", fmt.Sprintf("%d (%s)", g.VMID, g.Name), "drill", func(ctx context.Context, log jobLog) (string, string) {
		return p.drill(ctx, log, g, b, need.name, store, l.cfg.DrillPool, l.drillTiming)
	})
}

// copyNeeds is what a restored copy takes, from the backup's own settings.
type copyNeeds struct {
	name         string
	memory, disk int64 // bytes
}

var (
	diskSizeRE = regexp.MustCompile(`(?:^|,)size=(\d+(?:\.\d+)?)([KMGT]?)(?:,|$)`)
	memoryRE   = regexp.MustCompile(`^(?:current=)?(\d+)`)
)

func (p *proxmox) backupNeeds(ctx context.Context, g pveGuest, b pveBackup) (copyNeeds, error) {
	var conf string
	if err := p.do(ctx, "GET", "/nodes/"+g.Node+"/vzdump/extractconfig?volume="+url.QueryEscape(b.VolID), &conf); err != nil {
		return copyNeeds{}, err
	}
	n := parseNeeds(conf)
	if n.disk == 0 {
		n.disk = g.MaxDisk
	}
	return n, nil
}

func parseNeeds(conf string) copyNeeds {
	n := copyNeeds{memory: 512 << 20} // Proxmox's default
	for _, l := range strings.Split(conf, "\n") {
		if strings.HasPrefix(l, "[") {
			break // snapshots
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch {
		case k == "name", k == "hostname":
			n.name = v
		case k == "memory":
			if m := memoryRE.FindStringSubmatch(v); m != nil {
				mb, _ := strconv.ParseInt(m[1], 10, 64)
				n.memory = mb << 20
			}
		case diskKeyRE.MatchString(k) && !strings.Contains(v, "media=cdrom") && !strings.Contains(v, "backup=0"):
			if m := diskSizeRE.FindStringSubmatch(v); m != nil {
				size, _ := strconv.ParseFloat(m[1], 64)
				n.disk += int64(size * float64(map[string]int64{"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[m[2]]))
			}
		}
	}
	return n
}

// roomFor refuses a drill that would fill the storage or the node's
// memory.
func (p *proxmox) roomFor(ctx context.Context, node, store string, need copyNeeds) error {
	ss, err := p.storage(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, s := range ss {
		if s.Storage == store && (s.Node == node || s.Shared == 1) {
			found = true
			if free := s.MaxDisk - s.Disk; free < need.disk+need.disk/5 {
				return fmt.Errorf("%s has %.0f GB free, and the drill could need %.0f GB", store, float64(free)/(1<<30), float64(need.disk)*1.2/(1<<30))
			}
		}
	}
	if !found {
		return fmt.Errorf("there's no storage %q on node %s (HOMELAB_DRILL_STORAGE)", store, node)
	}
	_, ns, err := p.nodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range ns {
		if n.Node == node && n.MaxMem-n.Mem < need.memory+(1<<30) {
			return fmt.Errorf("node %s doesn't have the memory to run a second copy (it needs %.1f GB plus 1 GB spare)", n.Node, float64(need.memory)/(1<<30))
		}
	}
	return nil
}

func (p *proxmox) drill(ctx context.Context, log jobLog, g pveGuest, b pveBackup, name, store, pool string, tm drillTiming) (string, string) {
	who := fmt.Sprintf("%d (%s)", g.VMID, g.Name)
	made := time.Unix(b.CTime, 0).UTC().Format("2 Jan 2006 15:04 UTC")
	fail := func(what string, err error) (string, string) {
		log("%s: %v", what, err)
		return jobFailed, fmt.Sprintf("the restore drill of %s failed while %s: %v (backup from %s)", who, what, err, made)
	}
	var next any
	if err := p.do(ctx, "GET", "/cluster/nextid", &next); err != nil {
		return fail("finding a spare id", err)
	}
	id, err := strconv.Atoi(fmt.Sprint(next))
	if err != nil || id < 100 || id == g.VMID {
		return fail("finding a spare id", fmt.Errorf("proxmox answered %v", next))
	}
	base := fmt.Sprintf("/nodes/%s/%s/%d", g.Node, g.Type, id)
	v := url.Values{"vmid": {strconv.Itoa(id)}, "storage": {store}, "unique": {"1"}}
	if pool != "" {
		v.Set("pool", pool)
	}
	if g.Type == "qemu" {
		v.Set("archive", b.VolID)
	} else {
		v.Set("ostemplate", b.VolID)
		v.Set("restore", "1")
	}
	log("restoring the backup from %s to spare id %d on %s", made, id, store)
	begun := time.Now()
	upid, err := p.form(ctx, "POST", fmt.Sprintf("/nodes/%s/%s", g.Node, g.Type), v)
	if err != nil {
		return fail("starting the restore", err)
	}
	if err := p.await(ctx, g.Node, upid, tm.poll, tm.restore); err != nil {
		// Proxmox cleans up after a failed restore itself. Deleting here
		// could hit a guest someone else just made with that id.
		state, s := fail("restoring", err)
		return state, s + fmt.Sprintf(". Check whether guest %d was left behind", id)
	}
	took := time.Since(begun).Round(time.Second)
	log("restored in %s", took)

	what, detail, err := "", "", error(nil)
	if what, err = "isolating the copy", p.isolate(ctx, base, g.Type, id); err == nil {
		log("cut off from the network and the host's devices")
		what = "booting the copy"
		detail, err = p.bootCopy(ctx, base, g, tm)
	}
	if err == nil {
		log("%s", detail)
	}

	// The restore finished on an id that was free: the copy is ours.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if cerr := p.remove(cctx, base, g.Node, []string{drillName + strconv.Itoa(id), name}, tm); cerr != nil {
		log("deleting the copy: %v", cerr)
		s := fmt.Sprintf("the restore drill of %s left its copy behind: delete guest %d (%s%d) yourself: %v", who, id, drillName, id, cerr)
		if err != nil {
			s += fmt.Sprintf(". It had failed while %s: %v", what, err)
		}
		return jobFailed, s
	}
	log("the copy is deleted")
	if err != nil {
		return fail(what, err)
	}
	return jobOK, fmt.Sprintf("restore drill of %s: the backup from %s restored in %s and %s", who, made, took, detail)
}

var (
	diskKeyRE = regexp.MustCompile(`^(scsi|virtio|sata|ide|efidisk|tpmstate|mp)\d+$|^rootfs$`)
	unsafeRE  = regexp.MustCompile(`^(net|hostpci|usb|parallel|dev|virtiofs)\d+$|^(hookscript|args|lxc)$`)
)

// risky reports a setting that reaches outside the guest. A serial port
// that is only a socket is fine (cloud images boot with one).
func risky(k string, v any) bool {
	return unsafeRE.MatchString(k) || strings.HasPrefix(k, "serial") && strings.HasPrefix(fmt.Sprint(v), "/")
}

func (p *proxmox) guestConfig(ctx context.Context, base string) (map[string]any, error) {
	var c map[string]any
	return c, p.do(ctx, "GET", base+"/config", &c)
}

// isolate removes whatever could let the copy reach the network, the
// host or the real guest's data, and then reads the settings back:
// anything that's still there stops the drill.
func (p *proxmox) isolate(ctx context.Context, base, kind string, id int) error {
	c, err := p.guestConfig(ctx, base)
	if err != nil {
		return err
	}
	var drop []string
	for _, k := range sortedAny(c) {
		if risky(k, c[k]) && k != "lxc" || strings.HasPrefix(k, "mp") && diskKeyRE.MatchString(k) && strings.HasPrefix(fmt.Sprint(c[k]), "/") {
			drop = append(drop, k)
		}
	}
	name := drillName + strconv.Itoa(id)
	v := url.Values{"onboot": {"0"}, "protection": {"0"}}
	if kind == "qemu" {
		v.Set("name", name)
	} else {
		v.Set("hostname", name)
	}
	if len(drop) > 0 {
		v.Set("delete", strings.Join(drop, ","))
	}
	if _, err := p.form(ctx, "PUT", base+"/config", v); err != nil {
		return err
	}
	if c, err = p.guestConfig(ctx, base); err != nil {
		return err
	}
	return safeCopy(c, id)
}

// safeCopy says why a copy must not be started, or nil.
func safeCopy(c map[string]any, id int) error {
	if n := text(c["name"]) + text(c["hostname"]); n != drillName+strconv.Itoa(id) {
		return fmt.Errorf("its name is %q, not the drill's", n)
	}
	own := regexp.MustCompile(fmt.Sprintf(`(^|[^0-9])%d([^0-9]|$)`, id))
	for _, k := range sortedAny(c) {
		if risky(k, c[k]) {
			return fmt.Errorf("it still has %s, which could reach outside the copy", k)
		}
		if !diskKeyRE.MatchString(k) {
			continue
		}
		vol, _, _ := strings.Cut(fmt.Sprint(c[k]), ",")
		if vol == "none" || vol == "cdrom" {
			continue
		}
		_, volume, ok := strings.Cut(vol, ":")
		if ok && strings.HasPrefix(volume, "iso/") && strings.Contains(fmt.Sprint(c[k]), "media=cdrom") {
			continue
		}
		if !ok || !own.MatchString(volume) {
			return fmt.Errorf("its disk %s (%s) isn't its own", k, vol)
		}
	}
	return nil
}

// bootCopy starts the copy and says how far it got.
func (p *proxmox) bootCopy(ctx context.Context, base string, g pveGuest, tm drillTiming) (string, error) {
	c, err := p.guestConfig(ctx, base)
	if err != nil {
		return "", err
	}
	upid, err := p.form(ctx, "POST", base+"/status/start", nil)
	if err != nil {
		return "", err
	}
	if err := p.await(ctx, g.Node, upid, tm.poll, tm.boot); err != nil {
		return "", err
	}
	agent := g.Type == "qemu" && regexp.MustCompile(`^(enabled=)?1`).MatchString(fmt.Sprint(c["agent"]))
	start := time.Now()
	for {
		if !sleep(ctx, tm.poll) {
			return "", errors.New("it ran out of time")
		}
		var st struct {
			Status string `json:"status"`
		}
		if err := p.do(ctx, "GET", base+"/status/current", &st); err != nil {
			return "", err
		}
		if st.Status != "running" {
			return "", errors.New("it didn't stay up")
		}
		up := time.Since(start)
		if agent {
			if _, err := p.form(ctx, "POST", base+"/agent/ping", nil); err == nil {
				return "booted: its guest agent answered", nil
			}
			if up > tm.boot {
				return fmt.Sprintf("started and ran for %s, but its guest agent never answered, so whether the system inside booted isn't proven", up.Round(time.Second)), nil
			}
			continue
		}
		if up > tm.steady {
			if g.Type == "lxc" {
				return fmt.Sprintf("started and stayed up for %s", up.Round(time.Second)), nil
			}
			return fmt.Sprintf("started and ran for %s; without a guest agent, whether the system inside booted isn't proven", up.Round(time.Second)), nil
		}
	}
}

// remove deletes the copy, if the guest there still is the copy: by its
// drill name, or the backup's if it couldn't be renamed.
func (p *proxmox) remove(ctx context.Context, base, node string, names []string, tm drillTiming) error {
	c, err := p.guestConfig(ctx, base)
	if err != nil {
		return fmt.Errorf("couldn't check that it's still the copy: %w", err)
	}
	if n := text(c["name"]) + text(c["hostname"]); !slices.Contains(names, n) {
		return fmt.Errorf("the guest with that id is now called %q, so it was left alone; check whether it's yours", n)
	}
	if upid, err := p.form(ctx, "POST", base+"/status/stop", nil); err == nil {
		_ = p.await(ctx, node, upid, tm.poll, 2*time.Minute)
	}
	upid, err := p.form(ctx, "DELETE", base, url.Values{"purge": {"1"}})
	if err != nil {
		return err
	}
	return p.await(ctx, node, upid, tm.poll, 5*time.Minute)
}
