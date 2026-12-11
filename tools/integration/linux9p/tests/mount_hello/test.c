// SPDX-License-Identifier: GPL-2.0-only
/* Actual v9fs_hfs_mount ordering: cache option, enroll, validate, HELLO,
 * selection check; then the mounted superblock's mountinfo options (g64).
 * hfs_session_block's once-per-session log is checked directly, also under a
 * dropping ratelimit and through kill_sb's stop/retain fences (m64), and so is
 * the enrollment Bounds Sources floor (hfs_go_bounds, m64). z84 adds the
 * unmount stop of a once-reopened LIVE view, after the superblock teardown.
 * rx4 adds the optional Bounds.LiveFamilies: its range, its LedgerBytes term
 * and the stored value, against the daemon's constants.
 *
 * mount.inc, validate.inc, before_send.inc, show_options.inc, stop.inc,
 * kill_sb.inc and bounds.inc are verbatim production definitions; bounds_fixtures.inc holds
 * the daemon's Sources floor constants and real Bounds (see run.py). The VFS/module/tracepoint/p9 primitives, the
 * controlled registry lookups and the native exchange are explicit
 * substitutions. The exchange applies the real controlled pre-send HELLO
 * check and then echoes the sent payload as the runtime selection, exactly
 * like internal/guestbridge/service.go. Each case runs in a forked child so a
 * crash in one case is reported without hiding the others.
 */
#include "hfs_policy.h"
#include <assert.h>
#include <sys/wait.h>
#include <unistd.h>

unsigned int hfs_test_alloc_call, hfs_test_alloc_fail;
size_t hfs_test_last_allocation_size;
#define CHECK(e) do { if (!(e)) { fprintf(stderr, "%d: %s\n", __LINE__, #e); _exit(1); } } while (0)

/* Kernel/VFS primitives used by the mount and by show_options. */
struct module { int unused; };
struct user_namespace { int unused; };
struct file_system_type { int unused; };
struct super_block { void *s_fs_info; };
struct dentry { struct super_block *d_sb; };
struct workqueue_struct { int unused; };
/* hh4: abandon_work; queue_work below records the queued item. */
struct work_struct { void (*func)(struct work_struct *); unsigned int queued; };
#define INIT_WORK(w, f) ((w)->func = (f), (w)->queued = 0)
struct tracepoint { int unused; };
struct mutex { int held; };
typedef int spinlock_t;
typedef int atomic_t;
struct list_head { struct list_head *next, *prev; };
/* include/net/9p/client.h order: stock versions first, then the hfs ones. */
enum p9_proto_versions {
	p9_proto_legacy, p9_proto_2000u, p9_proto_2000L,
	p9_proto_hfs1, p9_proto_hfs11, p9_proto_hfs12, p9_proto_hfs13, p9_proto_hfs14,
};
struct seq_file { char buf[512]; size_t len; };
struct p9_client;
struct p9_trans_module {
	const char *name;
	int (*show_options)(struct seq_file *m, struct p9_client *client);
};
struct p9_client { int proto_version; unsigned int msize; struct p9_trans_module *trans_mod; };
#define DEFAULT_MSIZE (128 * 1024) /* net/9p/client.c in 6.1.190 */
/* Kernel log substitute: count and keep the last message, still print it. */
static unsigned int warnings;
static char last_warning[256];
static __attribute__((format(printf, 1, 2))) void test_warn(const char *f, ...)
{
	va_list args;

	va_start(args, f);
	vsnprintf(last_warning, sizeof(last_warning), f, args);
	va_end(args);
	warnings++;
	fputs(last_warning, stderr);
}
/* printk_ratelimited substitute. With ratelimit_drops set it drops the line,
 * as the kernel does inside a burst; hfs_session_block must not depend on it
 * (m64), since its once bit would otherwise hide the session's only line.
 */
static bool ratelimit_drops;
static unsigned int ratelimit_dropped;
#define pr_warn_ratelimited(...) (ratelimit_drops ? (void)ratelimit_dropped++ : test_warn(__VA_ARGS__))
#define pr_warn test_warn
#define test_and_set_bit(n, p) ((__atomic_fetch_or((p), 1UL << (n), __ATOMIC_SEQ_CST) >> (n)) & 1UL)
static void seq_puts(struct seq_file *m, const char *s)
{
	size_t n = strlen(s);

	CHECK(m->len + n < sizeof(m->buf));
	memcpy(m->buf + m->len, s, n + 1);
	m->len += n;
}
static __attribute__((format(printf, 2, 3))) void seq_printf(struct seq_file *m, const char *f, ...)
{
	va_list args;
	int n;

	va_start(args, f);
	n = vsnprintf(m->buf + m->len, sizeof(m->buf) - m->len, f, args);
	va_end(args);
	CHECK(n >= 0 && m->len + n < sizeof(m->buf));
	m->len += n;
}
#define SB_POSIXACL (1 << 16)
#define WQ_MEM_RECLAIM 8
#define THIS_MODULE ((struct module *)NULL)
#define WRITE_ONCE(x, v) ((x) = (v))
#define READ_ONCE(x) (x)
/* oc4: kill_sb/hfs_mount_fail order teardown flags before blocked. */
#define smp_wmb() __atomic_thread_fence(__ATOMIC_RELEASE)
#define ERR_PTR(e) ((void *)(intptr_t)(e))
#define PTR_ERR(p) ((long)(intptr_t)(p))
#define IS_ERR(p) ((uintptr_t)(p) >= (uintptr_t)-4095)
#define INIT_LIST_HEAD(h) do { (h)->next = (h); (h)->prev = (h); } while (0)
#define spin_lock_init(l) (*(l) = 0)
#define spin_lock_irqsave(l, f) do { (f) = 0; CHECK(!*(l)); *(l) = 1; } while (0)
#define spin_unlock_irqrestore(l, f) do { (void)(f); CHECK(*(l)); *(l) = 0; } while (0)
#define atomic_inc(a) (++*(a))
#define atomic_dec(a) (--*(a))
#define mutex_init(m) ((m)->held = 0)
static inline void mutex_lock(struct mutex *m) { CHECK(!m->held); m->held = 1; }
static inline void mutex_unlock(struct mutex *m) { CHECK(m->held); m->held = 0; }
static inline void list_add_tail(struct list_head *p, struct list_head *h)
{
	p->prev = h->prev; p->next = h; h->prev->next = p; h->prev = p;
}
static inline void list_del_init(struct list_head *p)
{
	p->prev->next = p->next; p->next->prev = p->prev; INIT_LIST_HEAD(p);
}
static inline bool uuid_equal(const uuid_t *a, const uuid_t *b) { return !memcmp(a, b, sizeof(*a)); }
static inline bool uuid_is_null(const uuid_t *a) { static const uuid_t zero; return uuid_equal(a, &zero); }

#include "enrollment_struct.inc"

struct hfs_session;
struct hfs_provider {
	struct module *owner;
	u32 features;
	int (*enroll)(const char *device, struct hfs_enrollment *enrollment);
	void (*retain)(struct hfs_session *session);
	int (*stop)(struct hfs_session *session);
};
/* Only the fields the mount and the controlled pre-send check touch. */
struct hfs_session {
	const struct hfs_provider *provider;
	u16 bridge_minor;
	struct hfs_enrollment enrollment;
	struct mutex lock, writer, retirement;
	spinlock_t processes_lock;
	struct list_head processes, requests, uncertain, descriptions, forgets;
	struct list_head object_numbers, view_tickets, view_families, global;
	struct list_head allocation_waiters; /* x84; hfs_session_new initializes */
	int allocation_wait;
	u64 next_claim, next_cell, next_inode, next_close, next_release;
	u32 nr_requests;
	struct workqueue_struct *control;
	struct work_struct abandon_work; /* hh4 */
	struct p9_client *client;
	void *control_completion, *retirement_completion;
	bool closing, unmounting, blocked, retained, terminal_pending;
	bool fd_attr; /* s64: the hfs_fdattr mount option */
	unsigned long block_reported;
	u16 exporter_error; /* oc4: printed by hfs_session_block */
	/* 5f4: counts its wake-ups (hfs_session_stop_wake); see wake_up_all. */
	int stop_wait;
	/* 6m4: hfs_retire_shared pins; always 0 here (nothing retires). */
	atomic_t budget_users;
};
struct hfs_controlled_mount {
	struct super_block *super;
	struct hfs_enrollment enrollment;
	struct hfs_session *session;
	bool stopping, retained;
	u32 cookies;
};
/* hfs_controlled_retain's registry walk; empty here (no rows to mark). */
static struct hfs_controlled_registry {
	u32 nr_mounts;
	struct hfs_controlled_mount *mounts[64];
} *hfs_controlled_registry;
/* Only the hfs_view fields hfs_controlled_stop reads (m64). */
typedef int wait_queue_head_t;
/* z84: LIVE is the phase a recall's REOPEN leaves behind; RECALLING one in flight. */
enum hfs_view_phase { HFS_VIEW_UNBOUND, HFS_VIEW_QUIESCENT, HFS_VIEW_LIVE, HFS_VIEW_RECALLING };
struct hfs_view {
	spinlock_t lock;
	wait_queue_head_t wait;
	u32 active, nr_dirty, nr_cached, nr_observations, nr_mappings;
	bool quiescent;
	enum hfs_view_phase phase;
};
/* 5f4: a wait queue is a wake-up counter, so the cases can check that a
 * block, kill_sb and a failed mount woke session->stop_wait.
 */
#define wake_up_all(w) ((void)++*(w))
#define init_waitqueue_head(w) ((void)(*(w) = 0))
#define WARN_ON_ONCE(p) ((p) ? (fprintf(stderr, "unexpected WARN %s\n", #p), abort(), 1) : 0)

/* Per-case fixture state; each case is a fresh forked child. */
enum echo { ECHO_SENT, ECHO_MAPPED, ECHO_TERMINAL };
static struct {
	u32 features;
	enum echo echo;
	unsigned int msize; /* negotiated msize the substituted client reports */
	bool enrolled, bound, created, mounted, retained;
	unsigned int hellos;
	char sent[256];
	const char *client_options; /* what p9_client_create received */
} fixture;

static struct mutex hfs_provider_lock;
static const struct hfs_provider *hfs_provider;
static atomic_t hfs_active_sessions;
static bool hfs_trace_registered;
static struct tracepoint exit_tracepoint, *hfs_exit_tracepoint;
static struct list_head hfs_sessions = { &hfs_sessions, &hfs_sessions };
static spinlock_t hfs_sessions_lock;
/* 6m4: unlisting waits for zero pins (kill_sb, failed mount); no case
 * pins, so the wait must pass at once. */
static wait_queue_head_t hfs_budget_wait;
#define atomic_read(a) (*(a))
#define wait_event(w, cond) do { (void)(w); if (!(cond)) abort(); } while (0)
static struct mutex hfs_controlled_lock;
static struct hfs_controlled_mount controlled_mount;
static struct user_namespace init_user_ns;
static struct workqueue_struct workqueue;
static struct p9_trans_module virtio = { "virtio", NULL }; /* trans_virtio has no show_options */
static struct p9_client client = { p9_proto_hfs14, 65536, &virtio };
static struct super_block super;
static struct dentry root = { &super };
static struct file_system_type fs_type;

static struct user_namespace *current_user_ns(void) { return &init_user_ns; }
static bool try_module_get(struct module *owner) { (void)owner; return true; }
static void module_put(struct module *owner) { (void)owner; }
#define __module_get(owner) ((void)(owner))
static struct workqueue_struct *alloc_workqueue(const char *name, int flags, int max)
{
	return &workqueue;
}
/* hh4: hfs_session_abandon_queue's queue_work; nothing runs it here. */
static bool queue_work(struct workqueue_struct *wq, struct work_struct *work)
{
	CHECK(wq == &workqueue);
	return !work->queued++;
}
/* hh4: the abandon pass itself (hfs_session_abandon) needs the transport and
 * is covered by controlled_received; here only who runs it, and when.
 */
static unsigned int abandon_passes, abandon_flushes_before, abandon_settles_before;
static unsigned int unmount_flushes, unmount_settles;
static void hfs_session_abandon(struct hfs_session *session)
{
	abandon_passes++;
	abandon_flushes_before = unmount_flushes;
	abandon_settles_before = unmount_settles;
}
static void hfs_session_abandon_work(struct work_struct *work) { abort(); }
#include "abandon_macros.inc"
static void hfs_process_exit(void *data, void *task) { }
static void check_trace_callback_type_sched_process_exit(void (*fn)(void *, void *)) { }
static void hfs_find_exit_tracepoint(struct tracepoint *tp, void *priv) { }
static void for_each_kernel_tracepoint(void (*fn)(struct tracepoint *, void *), void *priv)
{
	*(struct tracepoint **)priv = &exit_tracepoint;
}
static int tracepoint_probe_register(struct tracepoint *tp, void (*fn)(void *, void *), void *data)
{
	return 0;
}
static int hfs_fill_super(struct super_block *sb, void *data, int silent) { abort(); }
/* fill_super's only effect show_options needs: sb->s_fs_info = session. */
static struct dentry *mount_nodev(struct file_system_type *type, int flags, void *data,
				  int (*fill)(struct super_block *, void *, int))
{
	fixture.mounted = true;
	super.s_fs_info = data;
	return &root;
}
static int hfs_session_free(struct hfs_session *session) { free(session); return 0; }
/* The real parse_opts/p9_client_version are not compiled here. For the zq3
 * options they set trans virtio, exact version hfs1.4 and the requested msize;
 * the client reports exactly that (msize from the case, see DEFAULT_MSIZE).
 */
static struct p9_client *p9_client_create(const char *device, void *options)
{
	fixture.created = true;
	fixture.client_options = options;
	client.msize = fixture.msize;
	return &client;
}
static int hfs_controlled_bind_transport(struct hfs_session *session)
{
	fixture.bound = true;
	return 0;
}
static void fixture_retain(struct hfs_session *session)
{
	fixture.retained = true;
	free(session);
}
static int fixture_enroll(const char *device, struct hfs_enrollment *enrollment);
static const struct hfs_provider controlled_provider = {
	.features = HFS_MAPPED_FEATURES, .enroll = fixture_enroll, .retain = fixture_retain,
};

/* Controlled registry lookups; the pre-send HELLO comparison itself is real.
 * A successful enroll claims the mount, so a later failure is "consumed".
 */
static bool hfs_controlled_owns(struct hfs_session *session)
{
	return session && session->provider == &controlled_provider;
}
static bool hfs_controlled_consumed(struct hfs_session *session) { return fixture.enrolled; }
static struct hfs_controlled_mount *hfs_controlled_mount(struct hfs_session *session)
{
	return &controlled_mount;
}
static int hfs_controlled_live(struct hfs_controlled_mount *mount, bool super)
{
	CHECK(mount == &controlled_mount);
	return 0;
}
static int hfs_controlled_cleanup_live(struct hfs_controlled_mount *mount) { return -ESTALE; }
static bool hfs_controlled_cleanup_command(struct hfs_session *session, const char *operation,
					   const struct hfs_buf *payload)
{
	return false;
}
#include "before_send.inc"

/* Native exchange: real controlled pre-send check, then the runtime's echo
 * {"selection": <sent HELLO payload>, "status": "ACCEPTED"}. ECHO_MAPPED and
 * ECHO_TERMINAL replace the echo to prove the selection check is exact.
 */
static int hfs_control(struct hfs_session *session, const char *operation,
		       const struct hfs_buf *payload, bool reserved, struct hfs_json **out)
{
	struct hfs_buf reply;
	const char *selection;
	int err;

	*out = NULL;
	CHECK(!strcmp(operation, "HELLO") && fixture.enrolled && fixture.bound);
	err = hfs_controlled_before_send(session, operation, payload, reserved);
	if (err)
		return err;
	fixture.hellos++;
	CHECK(payload->len < sizeof(fixture.sent));
	memcpy(fixture.sent, payload->data, payload->len);
	fixture.sent[payload->len] = 0;
	selection = fixture.echo == ECHO_SENT ? fixture.sent :
		    fixture.echo == ECHO_MAPPED ? hfs_protocol_text(4) :
		    hfs_protocol_selected_text(4, HFS_TERMINAL_FEATURES);
	CHECK(!hfs_buf_init(&reply, 512));
	hfs_buf_literal(&reply, "{\"payload\":{\"selection\":");
	hfs_buf_literal(&reply, selection);
	hfs_buf_literal(&reply, ",\"status\":\"ACCEPTED\"}}");
	CHECK(!reply.error);
	err = hfs_json_parse(reply.data, reply.len, out);
	hfs_buf_free(&reply);
	return err;
}

#include "validate.inc"

static void uuid_fill(uuid_t *id, u8 seed) { memset(id->b, seed, sizeof(id->b)); }
static void uuid_text(struct hfs_buf *buf, u8 seed)
{
	hfs_buf_printf(buf, "\"%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x\"",
		       seed, seed, seed, seed, seed, seed, seed, seed,
		       seed, seed, seed, seed, seed, seed, seed, seed);
}

/* A complete valid lab-shaped context whose session equals the enrollment. */
static void fixture_context(struct hfs_enrollment *enrollment)
{
	static const char *const keys[] = {
		"authority_hash", "cluster", "configuration", "export", "exporter_incarnation",
		"fuse_session", "generation", "guest_boot", "guest_mount", "origin_incarnation",
		"origin_journal", "origin_node", "policy_hash", "registry_hash", "session", "vm",
		"volume",
	};
	struct hfs_buf buf;
	u32 i;

	CHECK(!hfs_buf_init(&buf, HFS_CONTEXT_MAX));
	for (i = 0; i < ARRAY_SIZE(keys); i++) {
		hfs_buf_printf(&buf, "%s\"%s\":", i ? "," : "{", keys[i]);
		if (strstr(keys[i], "_hash"))
			hfs_buf_printf(&buf, "\"%064x\"", 0x5a + i);
		else
			uuid_text(&buf, !strcmp(keys[i], "session") ? 0x10 : 0x20 + i);
	}
	hfs_buf_literal(&buf, "}");
	CHECK(!buf.error && buf.len < HFS_CONTEXT_MAX);
	memcpy(enrollment->context, buf.data, buf.len);
	enrollment->context_len = buf.len;
	hfs_buf_free(&buf);
}

/* Signed controlled enrollment substitute: it supplies the case's features
 * (the lab domain enrolls 32767) only when the mount calls provider->enroll.
 */
static int fixture_enroll(const char *device, struct hfs_enrollment *enrollment)
{
	CHECK(!fixture.enrolled && !strcmp(device, "hfs-test"));
	CHECK(!enrollment->protocol_features);
	enrollment->view_scope = HFS_SCOPE_CONTROLLED_LOCAL;
	enrollment->protocol_features = fixture.features;
	fixture_context(enrollment);
	uuid_fill(&enrollment->session, 0x10);
	uuid_fill(&enrollment->realm, 0x11);
	uuid_fill(&enrollment->anchor, 0x12);
	uuid_fill(&enrollment->nonce, 0x13);
	uuid_fill(&enrollment->view_control_nonce, 0x14);
	uuid_fill(&enrollment->acquisition_anchor, 0x15);
	uuid_fill(&enrollment->acquisition_nonce, 0x16);
	uuid_fill(&enrollment->control_anchor, 0x17);
	memcpy(enrollment->subject, "lab", 3);
	enrollment->subject_len = 3;
	fixture.enrolled = true;
	return 0;
}

#include "mount.inc"
#include "show_options.inc"

/* hfs_controlled_stop's view: by default one quiescent unbound view, so a
 * stop with no cookies succeeds and only its blocked fence is observed. The
 * z84 cases replace it with a once-reopened LIVE view.
 */
static struct hfs_view stop_view = { .quiescent = true, .phase = HFS_VIEW_UNBOUND };
static struct hfs_view *hfs_view_get(struct hfs_session *session) { return &stop_view; }
static void hfs_view_put(struct hfs_view *view) { CHECK(view == &stop_view); }
#include "stop.inc"

/* kill_sb primitives. begin_close and stop results come from the case.
 * kill_anon_super models eviction/truncation: it drops the cached pages the
 * case says the superblock teardown releases (z84), and the stop records
 * whether the teardown and the control flush already ran.
 */
static int unmount_close_err, unmount_stop_err;
static unsigned int unmount_retains, unmount_kills; /* unmount_flushes: hh4, above */
static u32 unmount_kill_releases;
static bool unmount_stop_after_flush;
static int hfs_controlled_begin_close(struct hfs_session *session) { return unmount_close_err; }
static void fixture_kill_anon_super(struct super_block *sb)
{
	unmount_kills++;
	stop_view.nr_cached -= unmount_kill_releases;
}
/* x84 waiter wake-up and z84 view settle: no waiter or view here.
 * unmount_settles is declared with the hh4 abandon fixture above.
 */
static void hfs_allocation_wake(struct hfs_session *session) { }
static void hfs_mmap_settle(struct hfs_session *session) { unmount_settles++; }
static int unmount_stop(struct hfs_session *session)
{
	int err;

	unmount_stop_after_flush = unmount_kills && unmount_flushes && unmount_settles;
	err = hfs_controlled_stop(session);
	return unmount_stop_err ? unmount_stop_err : err;
}
static void unmount_retain(struct hfs_session *session)
{
	unmount_retains++;
	hfs_controlled_retain(session);
}
static const struct hfs_provider unmount_provider = {
	.retain = unmount_retain, .stop = unmount_stop,
};
#define tracepoint_synchronize_unregister() ((void)0)
#define kill_anon_super(sb) fixture_kill_anon_super(sb)
#define flush_workqueue(wq) ((void)(wq), unmount_flushes++)
#include "kill_sb.inc"
#include "bounds.inc"
#include "bounds_fixtures.inc"

/* The zq3 mount (tools/lab/retained9p/bootstrap.py MOUNT_OPTIONS) and the
 * super options hfs_show_options must append to the VFS's "rw" for it.
 */
#define ZQ3_OPTIONS "trans=virtio,version=9P2000.L.hfs1.4,cache=mmap,msize=65536"
#define ZQ3_SHOWN ",cache=mmap,msize=65536,trans=virtio,version=9P2000.L.hfs1.4"
#define HFS14 "trans=virtio,version=9P2000.L.hfs1.4,"

struct mount_case {
	const char *name;
	const char *options;
	unsigned int msize; /* what the substituted client negotiates */
	u32 features;
	enum echo echo;
	int error;          /* expected mount result: 0 or a negative errno */
	bool enroll;        /* false: refused by the cache= check before enroll */
	bool hello;         /* whether a HELLO must reach the native exchange */
	const char *shown;  /* exact hfs_show_options output after a mount */
};

static const struct mount_case cases[] = {
	{ "control-16383", ZQ3_OPTIONS, 65536, HFS_MAPPED_FEATURES, ECHO_SENT, 0, true, true,
	  ZQ3_SHOWN },
	{ "terminal-32767", ZQ3_OPTIONS, 65536, HFS_TERMINAL_FEATURES, ECHO_SENT, 0, true, true,
	  ZQ3_SHOWN },
	/* msize equal to DEFAULT_MSIZE is still printed for hfs. */
	{ "terminal-32767-default-msize", HFS14 "cache=mmap,msize=131072", 131072,
	  HFS_TERMINAL_FEATURES, ECHO_SENT, 0, true, true,
	  ",cache=mmap,msize=131072,trans=virtio,version=9P2000.L.hfs1.4" },
	{ "terminal-32767-default-echo", ZQ3_OPTIONS, 65536, HFS_TERMINAL_FEATURES, ECHO_MAPPED,
	  -EPROTO, true, true, NULL },
	{ "control-16383-terminal-echo", ZQ3_OPTIONS, 65536, HFS_MAPPED_FEATURES, ECHO_TERMINAL,
	  -EPROTO, true, true, NULL },
	{ "unselected-features", ZQ3_OPTIONS, 65536, 12345, ECHO_SENT, -EPROTO, true, false, NULL },
	/* g64: anything but exactly one cache=mmap is refused before enroll. */
	{ "cache-missing", HFS14 "msize=65536", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	{ "no-options", NULL, 65536, HFS_TERMINAL_FEATURES, ECHO_SENT, -EINVAL, false, false, NULL },
	{ "cache-none", HFS14 "cache=none,msize=65536", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	{ "cache-loose", HFS14 "cache=loose,msize=65536", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "cache-fscache", HFS14 "cache=fscache,msize=65536", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "cache-mmap-prefix", HFS14 "cache=mmapx,msize=65536", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "cache-mmap-repeated", "cache=mmap," ZQ3_OPTIONS, 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "legacy-loose", ZQ3_OPTIONS ",loose", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	{ "legacy-fscache", ZQ3_OPTIONS ",fscache", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	{ "legacy-mmap-alias", HFS14 "mmap,msize=65536", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "cachetag", ZQ3_OPTIONS ",cachetag=zq3", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	/* s64: hfs_fdattr once and without a value turns the described
	 * GETATTR/SETATTR on and is shown after cache=mmap; anything else
	 * naming it is refused before enroll.
	 */
	{ "fdattr", ZQ3_OPTIONS ",hfs_fdattr", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT, 0,
	  true, true, ",cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4" },
	{ "fdattr-first", "hfs_fdattr," ZQ3_OPTIONS, 65536, HFS_MAPPED_FEATURES, ECHO_SENT, 0,
	  true, true, ",cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4" },
	{ "fdattr-repeated", ZQ3_OPTIONS ",hfs_fdattr,hfs_fdattr", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
	{ "fdattr-value", ZQ3_OPTIONS ",hfs_fdattr=1", 65536, HFS_TERMINAL_FEATURES, ECHO_SENT,
	  -EINVAL, false, false, NULL },
	{ "fdattr-empty-value", ZQ3_OPTIONS ",hfs_fdattr=", 65536, HFS_TERMINAL_FEATURES,
	  ECHO_SENT, -EINVAL, false, false, NULL },
};

/* The guest.py check_tuple / pod_fixture.py MOUNT_OPTIONS set must be a
 * subset of the super options "rw" + show_options for the zq3 mount.
 */
static void check_guest_tuple(const char *shown)
{
	static const char *const required[] = {
		"rw", "cache=mmap", "version=9P2000.L.hfs1.4", "msize=65536",
	};
	char line[600], padded[620];
	unsigned int i;

	snprintf(line, sizeof(line), "rw%s", shown);
	snprintf(padded, sizeof(padded), ",%s,", line);
	for (i = 0; i < ARRAY_SIZE(required); i++) {
		char token[64];

		snprintf(token, sizeof(token), ",%s,", required[i]);
		CHECK(strstr(padded, token));
	}
}

/* The mounted superblock's mountinfo super options (after "rw"). */
static void check_shown(const struct mount_case *c)
{
	struct seq_file m = { .len = 0 };

	m.buf[0] = 0;
	CHECK(!hfs_show_options(&m, &root));
	if (strcmp(m.buf, c->shown)) {
		fprintf(stderr, "show_options \"%s\" != \"%s\"\n", m.buf, c->shown);
		_exit(1);
	}
	printf("%s: rw%s\n", c->name, m.buf);
	if (c->msize == 65536)
		check_guest_tuple(m.buf);
}

/* Child body: one real mount attempt and its exact observable outcome. */
static void run_case(const struct mount_case *c)
{
	struct dentry *result;
	char expected[32];

	fixture.features = c->features;
	fixture.echo = c->echo;
	fixture.msize = c->msize;
	hfs_provider = &controlled_provider;
	result = v9fs_hfs_mount(&fs_type, 0, "hfs-test", (void *)c->options);
	CHECK(fixture.enrolled == c->enroll && !hfs_provider_lock.held);
	CHECK(fixture.hellos == (c->hello ? 1U : 0U));
	CHECK(fixture.created == c->hello && fixture.bound == c->hello);
	if (c->hello) {
		/* The HELLO is the enrolled selection, not the kzalloc'd default. */
		CHECK(!strcmp(fixture.sent, hfs_protocol_selected_text(4, c->features)));
		snprintf(expected, sizeof(expected), "\"features\":%u,", c->features);
		CHECK(strstr(fixture.sent, expected));
		/* The p9 client still receives the unmodified option string. */
		CHECK(fixture.client_options == c->options);
	}
	if (!c->enroll) {
		/* Refused before any session: nothing created, consumed or retained. */
		CHECK(IS_ERR(result) && PTR_ERR(result) == c->error);
		CHECK(!fixture.mounted && !fixture.retained && !hfs_active_sessions);
		return;
	}
	if (!c->error) {
		CHECK(result == &root && fixture.mounted && !fixture.retained);
		/* s64: the session carries the parsed hfs_fdattr. */
		CHECK(((struct hfs_session *)super.s_fs_info)->fd_attr ==
		      !!strstr(c->shown, "hfs_fdattr"));
		check_shown(c);
		return;
	}
	CHECK(IS_ERR(result) && PTR_ERR(result) == c->error);
	/* The claimed controlled identity stays owned after the failure. */
	CHECK(!fixture.mounted && fixture.retained);
}

/* s64: v9fs_mount refuses hfs_fdattr (any form) on a stock version, where
 * 9p would ignore it; other options, and look-alike names, are not hfs-only.
 */
static void run_stock_fdattr_case(void)
{
	CHECK(v9fs_hfs_only_option("trans=virtio,version=9P2000.L,hfs_fdattr"));
	CHECK(v9fs_hfs_only_option("hfs_fdattr=0,trans=virtio"));
	CHECK(!v9fs_hfs_only_option("trans=virtio,version=9P2000.L,cache=mmap"));
	CHECK(!v9fs_hfs_only_option("hfs_fdattrs,xhfs_fdattr,hfs_fdatt"));
	CHECK(!v9fs_hfs_only_option(""));
	CHECK(!v9fs_hfs_only_option(NULL));
}

/* Stock 9p keeps eliding the default msize; only hfs always prints it. */
static void run_stock_case(void)
{
	struct p9_client stock = { p9_proto_2000L, DEFAULT_MSIZE, &virtio };
	struct seq_file m = { .len = 0 };

	m.buf[0] = 0;
	CHECK(!p9_show_client_options(&m, &stock));
	CHECK(!strcmp(m.buf, ",trans=virtio"));
}

/* hfs_session_block logs the first block of each session once, with its
 * reason, operation and errno (zq3-r7 R7-2 had none), then stays silent.
 * Since oc4 it also logs the session's raw exporter ERROR reason ("-" none;
 * zq3-r12 R12-1's "-71" hid the exporter's answer).
 */
static void run_block_case(void)
{
	struct hfs_session *first = calloc(1, sizeof(*first));
	struct hfs_session *second = calloc(1, sizeof(*second));

	CHECK(first && second);
	hfs_session_block(first, "QUERY timeout", "GETATTR", -ETIMEDOUT);
	CHECK(first->blocked && warnings == 1 && first->stop_wait == 1);
	CHECK(strstr(last_warning, "blocked by QUERY timeout on GETATTR (-110), exporter ERROR -; later"));
	hfs_session_block(first, "process-exit failure", "PROCESS_EXIT", -EHOSTDOWN);
	CHECK(first->blocked && warnings == 1);
	second->exporter_error = HFS_ERROR_UNAVAILABLE;
	hfs_session_block(second, "uncertain control result", "VIEW_WAIT", -EHOSTDOWN);
	CHECK(second->blocked && warnings == 2 &&
	      strstr(last_warning, "blocked by uncertain control result on VIEW_WAIT (-112), exporter ERROR 5; later"));
	hfs_session_block(second, "uncertain claim result", NULL, -EPROTO);
	/* 5f4: every block wakes the view waits, logged or not. */
	CHECK(warnings == 2 && second->stop_wait == 2);
	free(first);
	free(second);
}

/* hh4: the first block of a controlled (minor >= 2) session with a control
 * queue queues its abandon_work once; a later block, a minor-0/1 session
 * and a session without its queue (a mount before alloc_workqueue) never
 * queue. hfs_session_new prepares the item.
 */
static void run_block_abandon_case(void)
{
	static const struct hfs_provider mapped = { .features = HFS_MAPPED_FEATURES };
	struct hfs_session *session = hfs_session_new(&mapped);
	struct hfs_session *legacy = calloc(1, sizeof(*legacy));
	struct hfs_session *unqueued = calloc(1, sizeof(*unqueued));

	CHECK(session && legacy && unqueued && session->bridge_minor == 4);
	CHECK(session->abandon_work.func == hfs_session_abandon_work &&
	      !session->abandon_work.queued);
	session->control = &workqueue;
	hfs_session_block(session, "QUERY timeout", "GETATTR", -ETIMEDOUT);
	CHECK(session->abandon_work.queued == 1 &&
	      (session->block_reported & (1UL << HFS_ABANDON_QUEUED)));
	hfs_session_block(session, "uncertain claim result", "GETATTR", -EPROTO);
	CHECK(session->abandon_work.queued == 1 && warnings == 1);
	legacy->bridge_minor = 1;
	legacy->control = &workqueue;
	hfs_session_block(legacy, "QUERY timeout", "GETATTR", -ETIMEDOUT);
	CHECK(!legacy->abandon_work.queued && legacy->block_reported == 1);
	unqueued->bridge_minor = 4;
	hfs_session_block(unqueued, "QUERY timeout", "GETATTR", -ETIMEDOUT);
	CHECK(!unqueued->abandon_work.queued && unqueued->block_reported == 1);
	CHECK(!abandon_passes); /* queueing sends nothing itself */
	free(session);
	free(legacy);
	free(unqueued);
}

/* m64: the once-per-session line survives a ratelimit burst. The pre-m64
 * pr_warn_ratelimited dropped it here and the once bit then hid it for good.
 */
static void run_block_ratelimit_case(void)
{
	struct hfs_session *session = calloc(1, sizeof(*session));

	CHECK(session);
	ratelimit_drops = true;
	hfs_session_block(session, "QUERY timeout", "GETATTR", -ETIMEDOUT);
	CHECK(session->blocked && warnings == 1 && !ratelimit_dropped);
	CHECK(strstr(last_warning, "blocked by QUERY timeout on GETATTR (-110)"));
	free(session);
}

/* m64 review: kill_sb of a session, through the real stop and retain fences.
 * Returns the session (kept: kill_sb retains it) after checking it is fenced.
 */
static struct hfs_session *unmount(int close_err, int stop_err)
{
	struct hfs_session *session = calloc(1, sizeof(*session));
	struct super_block sb = { session };
	unsigned int passes = abandon_passes;

	CHECK(session);
	session->provider = &unmount_provider;
	session->bridge_minor = 4; /* the zq3 mounts are hfs1.4 */
	INIT_LIST_HEAD(&session->global);
	unmount_close_err = close_err;
	unmount_stop_err = stop_err;
	v9fs_hfs_kill_super(&sb);
	/* hh4: exactly one final abandon pass, after the control flush (which
	 * ran any queued abandon_work) and before the settle and the stop.
	 */
	CHECK(abandon_passes == passes + 1 && abandon_flushes_before == unmount_flushes &&
	      abandon_settles_before + 1 == unmount_settles);
	CHECK(session->blocked && session->closing && session->retained);
	CHECK(session->stop_wait >= 1); /* 5f4: kill_sb woke the view waits */
	CHECK(controlled_mount.stopping && !sb.s_fs_info);
	CHECK(unmount_stop_after_flush); /* z84: stop follows teardown and flush */
	return session;
}

/* A clean unmount fences silently: no warn line for an expected close. A
 * failed stop or close in kill_sb still logs, and a retain outside kill_sb
 * (after a failed mount) logs as before.
 */
static void run_stop_block_case(void)
{
	struct hfs_session *clean, *stop_fault, *close_fault, *failed_mount;

	clean = unmount(0, 0);
	CHECK(warnings == 0 && unmount_retains == 1 && !clean->block_reported);
	stop_fault = unmount(0, -EBUSY);
	CHECK(warnings == 1 && unmount_retains == 2);
	CHECK(strstr(last_warning, "blocked by failed provider stop on STOP (-16)"));
	close_fault = unmount(-ESTALE, 0);
	CHECK(warnings == 2);
	CHECK(strstr(last_warning, "blocked by failed controlled close on UNMOUNT (-116)"));
	failed_mount = calloc(1, sizeof(*failed_mount));
	CHECK(failed_mount);
	hfs_controlled_retain(failed_mount);
	CHECK(failed_mount->blocked && warnings == 3);
	CHECK(strstr(last_warning, "blocked by controlled retain on RETAIN (0)"));
	free(clean);
	free(stop_fault);
	free(close_fault);
	free(failed_mount);
}

/* z84 (zq3-r10 R10-2): a recall's REOPEN leaves the view LIVE and not
 * quiescent. Once kill_sb has closed admission and torn the superblock down,
 * such a view with no remaining owner must stop silently; any remaining
 * owner must still refuse and log. Fails on the pre-z84 source (the stop
 * accepted only UNBOUND or quiescent views and ran before kill_anon_super).
 */
static void run_reopened_stop_case(void)
{
	struct hfs_session *idle, *torn_down, *cached, *active, *recalling;

	stop_view = (struct hfs_view){ .phase = HFS_VIEW_LIVE };
	idle = unmount(0, 0);
	CHECK(warnings == 0 && !idle->block_reported);
	/* Clean pages the teardown truncates no longer count. */
	stop_view = (struct hfs_view){ .phase = HFS_VIEW_LIVE, .nr_cached = 2 };
	unmount_kill_releases = 2;
	torn_down = unmount(0, 0);
	CHECK(warnings == 0 && !torn_down->block_reported && !stop_view.nr_cached);
	unmount_kill_releases = 0;
	/* A page that survives the teardown still refuses. */
	stop_view = (struct hfs_view){ .phase = HFS_VIEW_LIVE, .nr_cached = 1 };
	cached = unmount(0, 0);
	CHECK(warnings == 1 && cached->block_reported);
	CHECK(strstr(last_warning, "blocked by failed provider stop on STOP (-16)"));
	stop_view = (struct hfs_view){ .phase = HFS_VIEW_LIVE, .active = 1 };
	active = unmount(0, 0);
	CHECK(warnings == 2 && active->block_reported);
	/* Only LIVE is accepted without quiescence; a recall in flight is not. */
	stop_view = (struct hfs_view){ .phase = HFS_VIEW_RECALLING };
	recalling = unmount(0, 0);
	CHECK(warnings == 3 && recalling->block_reported);
	free(idle);
	free(torn_down);
	free(cached);
	free(active);
	free(recalling);
}

/* hfs_go_bounds on a Bounds JSON object for an enrollment of `domains`,
 * parsed as production parses the signed enrollment (original Go key order).
 */
/* rx4: *live is the LiveFamilies that hfs_go_bounds stores (0 without one). */
static int bounds_check_live(const char *text, u32 domains, u32 *live)
{
	struct hfs_json *json;
	int err;

	CHECK(!hfs_json_parse_go_enrollment(text, strlen(text), &json));
	err = hfs_go_bounds(json, 0, domains, live);
	hfs_json_free(json);
	return err;
}

static int bounds_check(const char *text, u32 domains)
{
	u32 live;

	return bounds_check_live(text, domains, &live);
}

/* The same Bounds with only Sources replaced. */
static void with_sources(char *out, size_t size, const char *bounds, u32 sources)
{
	const char *field = strstr(bounds, "\"Sources\":");
	const char *rest;

	CHECK(field);
	rest = field + strlen("\"Sources\":");
	while (*rest >= '0' && *rest <= '9')
		rest++;
	CHECK(snprintf(out, size, "%.*s\"Sources\":%u%s", (int)(field - bounds), bounds,
		       sources, rest) < (int)size);
}

/* viewcontrol.MinSources, from the Go constants run.py read. */
static u32 go_min_sources(u32 domains)
{
	return GO_BASELINESOURCES + 2 * domains + GO_ADMITTEDSOURCES + GO_SOURCERESERVE;
}

/* The kernel accepts Sources exactly in [MinSources(domains), MaxSources]. */
static void check_sources(const char *name, const char *bounds, u32 domains, u32 sources)
{
	bool accept = sources >= go_min_sources(domains) && sources <= GO_MAXSOURCES;
	char text[512];
	int err;

	with_sources(text, sizeof(text), bounds, sources);
	err = bounds_check(text, domains);
	printf("bounds %s domains=%u Sources=%u: %s\n", name, domains, sources,
	       err ? "refused" : "accepted");
	if (accept ? err != 0 : err != -EPROTO) {
		fprintf(stderr, "bounds %s domains=%u Sources=%u: got %d\n",
			name, domains, sources, err);
		_exit(1);
	}
}

/* m64: hfs_go_bounds mirrors viewcontrol.CheckSourceFloor. The real zq3 spec
 * Views and the guest-artifact enrollments are accepted at their own domain
 * counts; the floor is accepted and floor - 1 refused for 2 and 3 domains
 * (and 1, 62, 63), and MaxSources + 1 is refused.
 */
static void run_bounds_case(void)
{
	static const u32 domain_counts[] = { 1, 2, 3, 62, 63 };
	const char *artifacts = NULL;
	unsigned int i;

	CHECK(go_min_sources(2) == 8 && go_min_sources(3) == 10);
	for (i = 0; i < ARRAY_SIZE(real_bounds); i++) {
		CHECK(!bounds_check(real_bounds[i].bounds, real_bounds[i].domains));
		printf("bounds %s domains=%u: accepted as signed\n",
		       real_bounds[i].name, real_bounds[i].domains);
		if (!strcmp(real_bounds[i].name, "zq3-spec")) {
			CHECK(real_bounds[i].domains == 2);
			check_sources("zq3-spec", real_bounds[i].bounds, 2, go_min_sources(2));
			check_sources("zq3-spec", real_bounds[i].bounds, 2, go_min_sources(2) - 1);
		} else {
			CHECK(real_bounds[i].domains == 3);
			artifacts = real_bounds[i].bounds;
		}
	}
	CHECK(artifacts);
	for (i = 0; i < ARRAY_SIZE(domain_counts); i++) {
		u32 floor = go_min_sources(domain_counts[i]);

		check_sources("guest-artifacts", artifacts, domain_counts[i], floor - 1);
		check_sources("guest-artifacts", artifacts, domain_counts[i], floor);
		check_sources("guest-artifacts", artifacts, domain_counts[i], GO_MAXSOURCES);
		check_sources("guest-artifacts", artifacts, domain_counts[i], GO_MAXSOURCES + 1);
	}
}

/* rx4 (vv4 S4): the value of one unsigned Bounds field of a Bounds text. */
static u64 bounds_field(const char *bounds, const char *name)
{
	char key[40];
	const char *field;

	CHECK(snprintf(key, sizeof(key), "\"%s\":", name) < (int)sizeof(key));
	field = strstr(bounds, key);
	CHECK(field);
	return strtoull(field + strlen(key), NULL, 10);
}

/* The same eight-field Bounds with LedgerBytes replaced and, if tail is not
 * NULL, tail put before the closing brace (LedgerBytes is Go's last field).
 */
static void with_ledger(char *out, size_t size, const char *bounds,
			unsigned long long ledger, const char *tail)
{
	const char *field = strstr(bounds, "\"LedgerBytes\":");

	CHECK(field && !strstr(bounds, "LiveFamilies"));
	CHECK(snprintf(out, size, "%.*s\"LedgerBytes\":%llu%s}", (int)(field - bounds), bounds,
		       ledger, tail ?: "") < (int)size);
}

/* viewcontrol.validBounds' LedgerBytes floor with LiveFamiliesLedgerBytes,
 * from the Go constants run.py read (family_bound.go).
 */
static u64 go_ledger_floor(const char *bounds, u32 domains, u64 live)
{
	u64 floor = bounds_field(bounds, "Reservations") * (128ULL << 10) +
		bounds_field(bounds, "SourceBytes") * bounds_field(bounds, "Sources") * 3 +
		(bounds_field(bounds, "Tickets") + bounds_field(bounds, "ControlTickets")) *
			(128ULL << 10) +
		bounds_field(bounds, "Identities") * (32ULL << 10);

	if (live)
		floor += (u64)domains * (live + 1) * (GO_FAMILYROWBYTES + GO_SEALROWBYTES);
	return floor;
}

/* The kernel accepts a signed LiveFamilies exactly when the daemon does:
 * within [2, MaxLiveFamilies] and with LedgerBytes at or above the floor.
 * An accepted value is what hfs_go_bounds stores.
 */
static void check_live(const char *name, const char *bounds, u32 domains,
		       unsigned long long ledger, unsigned long long live)
{
	bool accept = live >= 2 && live <= GO_MAXSESSIONFAMILIES - 1 &&
		ledger >= go_ledger_floor(bounds, domains, live);
	char tail[48], text[512];
	u32 stored = 77;
	int err;

	CHECK(snprintf(tail, sizeof(tail), ",\"LiveFamilies\":%llu", live) < (int)sizeof(tail));
	with_ledger(text, sizeof(text), bounds, ledger, tail);
	err = bounds_check_live(text, domains, &stored);
	printf("bounds %s domains=%u LedgerBytes=%llu LiveFamilies=%llu: %s\n", name, domains,
	       ledger, live, err ? "refused" : "accepted");
	if ((accept ? err != 0 : err != -EPROTO) || stored != (accept ? live : 0)) {
		fprintf(stderr, "bounds %s domains=%u LedgerBytes=%llu LiveFamilies=%llu: got %d, stored %u\n",
			name, domains, ledger, live, err, stored);
		_exit(1);
	}
}

/* A Bounds text that is not what Go writes for a live enrollment: refused,
 * by the enrollment parser (a repeated key) or by hfs_go_bounds.
 */
static void refuse_live(const char *bounds, const char *tail)
{
	struct hfs_json *json = NULL;
	char text[512];
	u32 stored = 77;

	with_ledger(text, sizeof(text), bounds, bounds_field(bounds, "LedgerBytes"), tail);
	if (hfs_json_parse_go_enrollment(text, strlen(text), &json)) {
		printf("bounds tail %s: refused by the parser\n", tail);
		return;
	}
	hfs_json_free(json);
	CHECK(bounds_check_live(text, 2, &stored) == -EPROTO && !stored);
	printf("bounds tail %s: refused\n", tail);
}

/* zx4: the nine keys Go writes for a live enrollment, with LiveFamilies put
 * before the field `before` instead of last. The value (92) and every other
 * field are what check_live accepts for the zq3 spec, so only the position
 * can refuse it: hfs_go_bounds takes LiveFamilies in last position only.
 */
static void refuse_live_before(const char *bounds, const char *before)
{
	char key[40], text[512];
	const char *field;
	u32 stored = 77;

	CHECK(snprintf(key, sizeof(key), "\"%s\":", before) < (int)sizeof(key));
	field = strstr(bounds, key);
	CHECK(field && !strstr(bounds, "LiveFamilies"));
	CHECK(snprintf(text, sizeof(text), "%.*s\"LiveFamilies\":92,%s", (int)(field - bounds),
		       bounds, field) < (int)sizeof(text));
	if (bounds_check_live(text, 2, &stored) != -EPROTO || stored) {
		fprintf(stderr, "bounds LiveFamilies before %s: not refused -EPROTO, stored %u\n",
			before, stored);
		_exit(1);
	}
	printf("bounds LiveFamilies before %s: refused\n", before);
}

/* The kernel's copies of the Go constants (bounds.inc) and its compile-time
 * family bound, which LiveFamilies + 1 must not exceed; then the real Bounds
 * (the zq3 spec's and the guest artifacts'), which without LiveFamilies must
 * be accepted as before, storing 0. tx4: the zq3 spec signs LiveFamilies
 * (ZQ3_SPEC_LIVE_FAMILIES); run.py writes its eight-field Bounds here and
 * run_live_bounds_case checks the signed value.
 */
static void live_bounds_inputs(const char **zq3, const char **artifacts)
{
	u32 stored = 77;
	unsigned int i;

	CHECK(KERNEL_VIEW_FAMILIES_MAX == GO_MAXSESSIONFAMILIES);
	CHECK(HFS_GO_LIVE_FAMILIES_MIN == 2 &&
	      HFS_GO_LIVE_FAMILIES_MAX == KERNEL_VIEW_FAMILIES_MAX - 1 &&
	      HFS_GO_FAMILY_ROW_BYTES == GO_FAMILYROWBYTES &&
	      HFS_GO_SEAL_ROW_BYTES == GO_SEALROWBYTES);
	for (i = 0; i < ARRAY_SIZE(real_bounds); i++) {
		CHECK(!bounds_check_live(real_bounds[i].bounds, real_bounds[i].domains, &stored) &&
		      !stored);
		stored = 77;
		if (!strcmp(real_bounds[i].name, "zq3-spec"))
			*zq3 = real_bounds[i].bounds;
		else
			*artifacts = real_bounds[i].bounds;
	}
	CHECK(*zq3 && *artifacts);
}

/* rx4 (vv4 S4, design 3.8): hfs_go_bounds accepts the eight Bounds fields or
 * the eight plus LiveFamilies, with viewcontrol.ValidLiveFamilies' range and
 * validBounds' LedgerBytes term. The zq3 spec (two domains, 524,288 bytes of
 * slack) takes 92 and not 93 (design 3.6); an enrollment without the field
 * is accepted as before and stores 0.
 */
static void run_live_bounds_case(void)
{
	static const u64 lives[] = { 0, 1, 2, 3, 64, 92, 93, 128, 4094, 4095, 4096, 65536 };
	const char *zq3 = NULL, *artifacts = NULL;
	u64 ledger, floor;
	unsigned int i;

	live_bounds_inputs(&zq3, &artifacts);
	ledger = bounds_field(zq3, "LedgerBytes");
	CHECK(ledger - go_ledger_floor(zq3, 2, 0) == 524288);
	/* tx4 (vv4 S6): the value the zq3 spec signs fits its LedgerBytes and
	 * the kernel accepts and stores it.
	 */
	CHECK(ZQ3_SPEC_LIVE_FAMILIES == 92 &&
	      ledger >= go_ledger_floor(zq3, 2, ZQ3_SPEC_LIVE_FAMILIES));
	check_live("zq3-spec signed", zq3, 2, ledger, ZQ3_SPEC_LIVE_FAMILIES);
	for (i = 0; i < ARRAY_SIZE(lives); i++) {
		check_live("zq3-spec", zq3, 2, ledger, lives[i]);
		/* With the largest LedgerBytes only the range decides. */
		check_live("zq3-spec", zq3, 2, 512ULL << 20, lives[i]);
	}
	/* The term counts LiveFamilies + 1 rows per domain: exactly at the floor
	 * is accepted, one byte below refused, for 1, 2 and 3 domains.
	 */
	for (i = 1; i <= 3; i++) {
		floor = go_ledger_floor(artifacts, i, 8);
		CHECK(floor == go_ledger_floor(artifacts, i, 0) + i * 9ULL * 2816);
		check_live("guest-artifacts", artifacts, i, floor, 8);
		check_live("guest-artifacts", artifacts, i, floor - 1, 8);
		check_live("guest-artifacts", artifacts, i, floor - 1, 7);
	}
	/* Only Go's own text: the field last, once, a plain number in range. */
	refuse_live(zq3, ",\"LiveFamilies\":\"92\"");
	refuse_live(zq3, ",\"LiveFamilies\":-92");
	refuse_live(zq3, ",\"LiveFamilies\":null");
	refuse_live(zq3, ",\"LiveFamilie\":92");
	refuse_live(zq3, ",\"LiveFamilies\":92,\"LiveFamilies\":92");
	refuse_live(zq3, ",\"LiveFamilies\":92,\"More\":1");
	refuse_live(zq3, ",\"Live\":1,\"LiveFamilies\":92");
	/* zx4: nine keys, LiveFamilies itself first or second to last. */
	refuse_live_before(zq3, "WorkBytes");
	refuse_live_before(zq3, "LedgerBytes");
}

/* Fork one child per case so a crash is reported without hiding the rest. */
static bool run_child(const char *name, const struct mount_case *c, void (*body)(void))
{
	int status;
	pid_t child;

	fflush(NULL);
	child = fork();
	CHECK(child >= 0);
	if (!child) {
		if (c)
			run_case(c);
		else
			body();
		fflush(NULL);
		_exit(0);
	}
	CHECK(waitpid(child, &status, 0) == child);
	if (WIFEXITED(status) && !WEXITSTATUS(status)) {
		printf("PASS %s\n", name);
		return true;
	}
	printf("FAIL %s (status 0x%x)\n", name, status);
	return false;
}

int main(void)
{
	unsigned int i, failures = 0;

	for (i = 0; i < ARRAY_SIZE(cases); i++)
		failures += !run_child(cases[i].name, &cases[i], NULL);
	failures += !run_child("stock-default-msize", NULL, run_stock_case);
	failures += !run_child("stock-fdattr-refused", NULL, run_stock_fdattr_case);
	failures += !run_child("session-block-once", NULL, run_block_case);
	failures += !run_child("session-block-ratelimit", NULL, run_block_ratelimit_case);
	failures += !run_child("session-block-abandon", NULL, run_block_abandon_case);
	failures += !run_child("unmount-fence-log", NULL, run_stop_block_case);
	failures += !run_child("unmount-reopened-view", NULL, run_reopened_stop_case);
	failures += !run_child("enrollment-sources-floor", NULL, run_bounds_case);
	failures += !run_child("enrollment-live-families", NULL, run_live_bounds_case);
	printf("mount_hello cases=%zu failures=%u\n", ARRAY_SIZE(cases) + 9, failures);
	return failures ? 1 : 0;
}
