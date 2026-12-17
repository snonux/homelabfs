/* SPDX-License-Identifier: GPL-2.0-only */
/* Explicit portable kernel primitive boundary, never a proof implementation. */
#ifndef HFS_C6_RUNTIME_COMPAT_H
#define HFS_C6_RUNTIME_COMPAT_H
#include "hfs_codec_compat.h"
#include "hfs_protocol.h"
#include "kernel_format.h"
#include <assert.h>
#include <pthread.h>
#include <stdatomic.h>
/* 1h4: view->retirement_releases (hfs_view.h; hfs_view_retire_wait, hfs_retirement_unlock). */
typedef atomic_long atomic_long_t;
#define atomic_long_read(p) atomic_load(p)
#define atomic_long_inc(p) ((void)atomic_fetch_add((p),1))
#include <time.h>
#include <unistd.h>
#include <sys/types.h>
#include <sys/stat.h>
#include <openssl/evp.h>
#include <openssl/rand.h>
typedef atomic_int atomic_t;
struct file_system_type;
#define MAX_NON_LFS 0x7fffffff
static inline void sort(void *p,size_t n,size_t s,int (*cmp)(const void *,const void *),void *swap) { (void)swap;qsort(p,n,s,cmp); }
typedef int8_t s8;
typedef pthread_mutex_t spinlock_t;
/* rx4: holder is the pthread that holds the mutex, 0 when free, so that the
 * production lockdep_assert_held is a real check here (below). */
struct mutex { pthread_mutex_t native; _Atomic unsigned long holder; };
struct list_head { struct list_head *next, *prev; };
struct kref { atomic_int refcount; };
typedef struct { int unused; } wait_queue_head_t;
struct workqueue_struct;
struct work_struct { void (*function)(struct work_struct *); bool queued; struct workqueue_struct *queue; };
struct delayed_work { struct work_struct work; };
struct workqueue_struct { struct work_struct *pending[32]; unsigned count; };
#define INIT_WORK(work,fn) (*(work)=(struct work_struct){.function=(fn)})
#define INIT_DELAYED_WORK(delayed,fn) INIT_WORK(&(delayed)->work,fn)
#define to_delayed_work(work) container_of(work,struct delayed_work,work)
#define WQ_UNBOUND 1
#define WQ_MEM_RECLAIM 2
struct workqueue_struct *alloc_workqueue(const char *,unsigned,unsigned);
bool queue_work(struct workqueue_struct *,struct work_struct *);
bool queue_delayed_work(struct workqueue_struct *,struct delayed_work *,unsigned long);
bool cancel_delayed_work_sync(struct delayed_work *);
void flush_workqueue(struct workqueue_struct *);
void destroy_workqueue(struct workqueue_struct *);
struct module;
struct inode;
struct pid { int number, refs; };
struct signal_struct { atomic_t live; };
struct task_struct { unsigned flags; struct pid *pid; struct signal_struct *signal; };
#define PF_EXITING 2U
typedef void *fl_owner_t;
#define kvzalloc(size, flags) kzalloc(size, flags)
extern struct task_struct primitive_current_task;
#define current (&primitive_current_task)
#define PF_KTHREAD 1U
#define task_tgid(task) ((task)->pid)
static inline struct pid *get_pid(struct pid *pid) { pid->refs++;return pid; }
/* As the kernel's, put_pid(NULL) is a no-op (hfs_capture_owned's fail path
 * after a refused PROCESS_EXIT unit, before the candidate has a pid). */
static inline void put_pid(struct pid *pid) { if(!pid)return;assert(pid->refs>0);pid->refs--; }
struct cred;
struct device;
struct user_namespace;
struct super_operations;
struct dentry;
/* s_magic..s_root are the fields the actual hfs_fill_super sets (w54). */
struct super_block { void *s_fs_info; dev_t s_dev; struct user_namespace *s_user_ns;
 unsigned long s_magic; const struct super_operations *s_op; long long s_maxbytes;
 unsigned long s_blocksize; unsigned char s_blocksize_bits; u32 s_time_gran; struct dentry *s_root; };
/* nrpages: wj4, hfs_view_unmark_idle_locked keeps a mark while it is not 0
 * (always 0 here: the fixture has no page cache). */
struct address_space { bool exiting; const struct address_space_operations *a_ops; unsigned long nrpages; };
/* et4 (kt4): i_state..i_data are the fields the actual hfs_inode_get,
 * hfs_inode_get_fail and hfs_evict_inode use (inode.inc, et4_test.inc). */
struct inode_operations;
struct file_operations;
struct inode { struct address_space *i_mapping; struct super_block *i_sb; int refs; unsigned short i_mode;
 unsigned long i_state; spinlock_t i_lock; unsigned long i_ino; const struct inode_operations *i_op;
 const struct file_operations *i_fop; struct address_space i_data; };
struct file { struct inode *inode; void *private_data; };
struct vm_area_struct { struct file *vm_file; };
struct page { bool locked,compound,anon,marker,uptodate,mapped,writeback,pinned,dirty; void *private; int refs;u8 data[4096]; };
struct folio { struct page page; struct address_space *mapping; };
struct device { unsigned references; bool registered; const char *name; };
struct p9_client { void *trans; void *trans_mod; int status; int proto_version;u32 msize;struct mutex hfs_control_tag,hfs_wait_tag; };
#define container_of(p,t,m) ((t *)((char *)(p)-offsetof(t,m)))
#define LIST_HEAD(name) struct list_head name = { &name, &name }
#define INIT_LIST_HEAD(h) ((h)->next=(h)->prev=(h))
#define list_empty(h) ((h)->next==(h))
#define list_for_each_entry(p,h,m) for(p=container_of((h)->next,__typeof__(*p),m); &p->m!=(h); p=container_of(p->m.next,__typeof__(*p),m))
#define list_for_each_entry_safe(p,n,h,m) for(p=container_of((h)->next,__typeof__(*p),m),n=container_of(p->m.next,__typeof__(*p),m); &p->m!=(h); p=n,n=container_of(n->m.next,__typeof__(*n),m))
static inline void list_add_tail(struct list_head *p,struct list_head *h) { p->prev=h->prev;p->next=h;h->prev->next=p;h->prev=p; }
static inline void list_del(struct list_head *p) { p->prev->next=p->next;p->next->prev=p->prev; }
static inline void list_move_tail(struct list_head *p,struct list_head *h) { list_del(p);list_add_tail(p,h); }
static inline void list_del_init(struct list_head *p) { list_del(p);INIT_LIST_HEAD(p); }
#define DEFINE_MUTEX(name) struct mutex name = { PTHREAD_MUTEX_INITIALIZER, 0 }
#define mutex_init(m) do { assert(!pthread_mutex_init(&(m)->native,NULL)); atomic_store(&(m)->holder,0); } while(0)
/* 9n4: every mutex_lock passes the consumer's primitive boundary, which can
 * start a concurrent retirement round before the caller waits (BUSY_RETIRE). */
extern void primitive_mutex_lock(struct mutex *);
#define mutex_lock(m) primitive_mutex_lock(m)
/* rx4 (vv4 S4, precondition P-G): every mutex records its holder while it is
 * held (primitive_mutex_lock, mutex_trylock; cleared before the unlock), and
 * lockdep_assert_held aborts unless the calling thread is that holder. The
 * kernel compiles the assertion away without lockdep; here it runs on every
 * VIEW_RETIRE of every scenario (hfs_view_retire_send: the sender holds
 * session->retirement). */
#define primitive_mutex_held(m) atomic_store(&(m)->holder,(unsigned long)pthread_self())
#define lockdep_assert_held(m) assert(atomic_load(&(m)->holder)==(unsigned long)pthread_self())
/* re4: hfs_view_retire_try. */
#define mutex_trylock(m) (!pthread_mutex_trylock(&(m)->native)&&(primitive_mutex_held(m),1))
extern void primitive_after_mutex_unlock(struct mutex *);
#define mutex_unlock(m) do { atomic_store(&(m)->holder,0); assert(!pthread_mutex_unlock(&(m)->native)); primitive_after_mutex_unlock(m); } while(0)
#define spin_lock_init(m) assert(!pthread_mutex_init(m,NULL))
/* at4: hfs_inode.c's hfs_grant_lock. */
#define DEFINE_SPINLOCK(name) spinlock_t name = PTHREAD_MUTEX_INITIALIZER
#define spin_lock(m) assert(!pthread_mutex_lock(m))
#define spin_unlock(m) assert(!pthread_mutex_unlock(m))
#define spin_lock_irqsave(m,f) ((void)(f),spin_lock(m))
#define spin_unlock_irqrestore(m,f) ((void)(f),spin_unlock(m))
#define READ_ONCE(p) __atomic_load_n(&(p),__ATOMIC_ACQUIRE)
/* oc4: teardown flags before blocked (hfs_session_poll_halt). */
#define smp_wmb() __atomic_thread_fence(__ATOMIC_RELEASE)
#define smp_rmb() __atomic_thread_fence(__ATOMIC_ACQUIRE)
#define WRITE_ONCE(p,v) __atomic_store_n(&(p),v,__ATOMIC_RELEASE)
/* hfs_session_block's once-per-session flag (g64). */
#define test_and_set_bit(n,p) ((__atomic_fetch_or((p),1UL<<(n),__ATOMIC_SEQ_CST)>>(n))&1UL)
/* hfs_mmap_fail also marks hfs_session_block's bit (1a4). */
#define set_bit(n,p) ((void)__atomic_fetch_or((p),1UL<<(n),__ATOMIC_SEQ_CST))
/* Any WARN fails the run (primitive_warn aborts), except where a test sets
 * primitive_warn_expected to count one it requires (et4: hfs_free_inode's
 * leaked-unit WARN, M34). */
extern void primitive_warn(const char *);
#define WARN_ON_ONCE(p) ((p)?(primitive_warn(#p),1):0)
/* et4 (M34): set while a test runs an RCU callback (hfs_free_inode); no
 * mutex may be taken then (primitive_mutex_lock asserts it). */
extern bool primitive_in_rcu;
/* et4: hfs_call_unit's missing-unit WARN (G10) fails the run like any WARN. */
#define WARN_ONCE(p,...) ((p)?(fprintf(stderr,"unexpected WARN " __VA_ARGS__),abort(),1):0)
#define EXPORT_SYMBOL_GPL(name)
#define __init
#define late_initcall(name)
#define THIS_MODULE NULL
#define try_module_get(m) ((void)(m),true)
void primitive_module_put(void *);
#define module_put(m) primitive_module_put(m)
#define might_sleep() ((void)0)
#define likely(p) (p)
#define unlikely(p) (p)
#define check_add_overflow(a,b,out) __builtin_add_overflow(a,b,out)
#define kcalloc(n,s,g) kvcalloc(n,s,g)
#define kmalloc(n,g) kvmalloc(n,g)
#define kmemdup(p,n,g) ({ void *q=kvmalloc(n,g);if(q)memcpy(q,p,n);q; })
#define P9_NOTAG 65535U
#define HZ 1000UL
#define msecs_to_jiffies(n) (n)
#define time_after_eq(a,b) ((long)((a)-(b))>=0)
/* p84: the bounded background pressure hold in hfs_mmap_pressure. */
#define time_before(a,b) ((long)((a)-(b))<0)
/* ml4: per-request charging of nested service time. The single-threaded
 * consumer runs host commands nested in a request's scheduling yield
 * (consumer.c primitive_sleep); a kernel would run them on other threads, so
 * their serialized service time must not count against the yielding
 * request's deadlines (terminal-kernel80's 80-request fill nests 79 deep and
 * exceeded the first request's 30 s next to a kernel build, k84).
 *
 * jiffies is CLOCK_MONOTONIC minus primitive_nested_milliseconds. While
 * consumer.c's CLOCK_SPLIT_BEGIN..CLOCK_SPLIT_END is active, the yield loop
 * adds each nested command's real service time to it once that command
 * returns: the yielding request's clock resumes where it stood, while the
 * nested request was charged its own time (and nothing nested deeper still).
 * Every bounded wait stays live: each request's own 30 s hfs_transport
 * deadline, wait_event_timeout below and every other jiffies deadline. A
 * stalled nested request therefore fails with its own -ETIMEDOUT, where
 * k84's CLOCK_HOLD (which froze jiffies for the whole fill) hung until the
 * 600 s go test timeout. The host's time to answer a yield is still charged
 * to the yielding request, as a kernel's sleep would be.
 *
 * Trade-off: after a nested command returns, the yielding request reads up
 * to that command's service time less than the nested request last read. A
 * stamp a nested request left in shared state (retire_after,
 * pressure_after, pressure_held_since) can therefore lie that far in the
 * yielding request's future. The patch series compares such stamps with the
 * signed time_before/time_after_eq, so that only delays a rate-limited kick
 * or extends a pressure hold; nothing wraps. Outside the split (every other
 * scenario) the offset stays 0 and jiffies is CLOCK_MONOTONIC exactly.
 */
extern unsigned long primitive_nested_milliseconds;
static inline unsigned long primitive_monotonic_milliseconds(void) {
 struct timespec t;assert(!clock_gettime(CLOCK_MONOTONIC,&t));return t.tv_sec*1000UL+t.tv_nsec/1000000;
}
static inline unsigned long primitive_milliseconds(void) {
 return primitive_monotonic_milliseconds()-__atomic_load_n(&primitive_nested_milliseconds,__ATOMIC_RELAXED);
}
#define jiffies primitive_milliseconds()
/* f45: the recall timing records' clocks (hfs_view_stop's stop wait in
 * hfs_view.c and the recall phase records of hfs_mmap.c). Real clocks, as in
 * tests/view/compat.h: the records are evidence, and no scenario here reads
 * their values. Not shifted by primitive_nested_milliseconds: no timing
 * value is compared with a jiffies deadline.
 */
static inline unsigned long long primitive_clock_ns(clockid_t id) {
 struct timespec t;assert(!clock_gettime(id,&t));return t.tv_sec*1000000000ULL+t.tv_nsec;
}
#define ktime_get_ns() primitive_clock_ns(CLOCK_MONOTONIC)
#define ktime_get_real_ns() primitive_clock_ns(CLOCK_REALTIME)
#define NSEC_PER_USEC 1000ULL
#define div_u64(a,b) ((unsigned long long)(a)/(unsigned long long)(b))
void primitive_sleep(unsigned long,unsigned long);
#define usleep_range(a,b) primitive_sleep(a,b)
/* z84: hfs_mmap_settle's bounded poll. A plain sleep, not the host-yielding
 * primitive_sleep: the wait is local to kill_sb.
 */
#define msleep(ms) usleep((ms)*1000UL)
/* z25: printk_ratelimited keeps its state in one static per macro expansion
 * (by default 10 lines per 5 s), not per message text. This model keeps
 * that, so a test can show that a burst at one call site does not use up
 * another's limit (z25_test.inc). primitive_note counts the lines it
 * printed and keeps the last one, in the kernel's format. Two differences
 * from the kernel that no test depends on: the window restarts at >= 5 s
 * (the kernel: > 5 s), and a contended caller waits for a mutex (the kernel
 * drops its line on a failed trylock). primitive_note_epoch is the model's
 * own: a test advances it to start every expansion's window afresh,
 * whatever ran before it.
 */
struct primitive_ratelimit { unsigned long begin; unsigned printed,epoch; };
extern unsigned primitive_note_lines,primitive_note_epoch;
extern char primitive_note_last[512];
void primitive_note(struct primitive_ratelimit *,const char *,...) __attribute__((format(printf,2,3)));
#define pr_warn_ratelimited(...) do { static struct primitive_ratelimit hfs_limit;primitive_note(&hfs_limit,__VA_ARGS__); } while(0)
/* 2f4: hfs_view_grant_settle's lines (rate-limited pr_info in the kernel). */
#define pr_info_ratelimited(...) fprintf(stderr,__VA_ARGS__)
/* hfs_session_block's once-per-session line is a plain pr_warn since m64. */
#define pr_warn(...) fprintf(stderr,__VA_ARGS__)
static inline void kref_init(struct kref *k) { atomic_init(&k->refcount,1); }
static inline void kref_get(struct kref *k) { atomic_fetch_add(&k->refcount,1); }
static inline void kref_put(struct kref *k,void (*release)(struct kref *)) { if(atomic_fetch_sub(&k->refcount,1)==1)release(k); }
#define refcount_read(p) atomic_load(p)
#define init_waitqueue_head(q) ((void)(q))
#define wake_up_all(q) ((void)(q))
/* 5f4: hfs_view_watch_stops' extra entry on session->stop_wait. Wake-ups are
 * no-ops and the waits below poll their condition, so the entry is inert.
 */
struct wait_queue_entry { void *private; };
#define init_waitqueue_entry(e,task) ((e)->private=(void *)(task))
#define add_wait_queue(q,e) ((void)(q),(void)(e))
#define remove_wait_queue(q,e) ((void)(q),(void)(e))
#define wait_event(q,p) do { (void)(q);while(!(p))usleep(100); } while(0)
#define wait_event_killable(q,p) ({wait_event(q,p);0;})
/* x84: hfs_call's fence wait. wake_up_all is a no-op here, so poll the
 * condition until it holds or the timeout passes. */
#define wait_event_timeout(q,p,t) ({ unsigned long __end=jiffies+(t);(void)(q); \
 while(!(p)&&time_before(jiffies,__end))usleep(100); (long)((p)?1:0); })
#define wait_event_killable_timeout(q,p,t) wait_event_timeout(q,p,t)
typedef int gfp_t;
enum migrate_mode { MIGRATE_ASYNC };
struct address_space_operations {
 bool (*dirty_folio)(struct address_space *,struct folio *);
 int (*launder_folio)(struct folio *);
 void (*invalidate_folio)(struct folio *,size_t,size_t);
 bool (*release_folio)(struct folio *,gfp_t);
 void (*free_folio)(struct folio *);
 int (*migrate_folio)(struct address_space *,struct folio *,struct folio *,enum migrate_mode);
};
#define PageLocked(p) ((p)->locked)
#define PageCompound(p) ((p)->compound)
#define PageAnon(p) ((p)->anon)
#define PageDirty(p) ((p)->dirty)
#define PageWriteback(p) ((p)->writeback)
#define PagePrivate(p) ((p)->private != NULL)
#define PageHfsnogup(p) ((p)->marker)
#define SetPageHfsnogup(p) ((p)->marker=true)
#define ClearPageHfsnogup(p) ((p)->marker=false)
#define get_page(p) ((p)->refs++)
#define put_page(p) ((p)->refs--)
#define lock_page(p) ((p)->locked=true)
#define unlock_page(p) ((p)->locked=false)
#define page_mapped(p) ((p)->mapped)
#define page_mapping(p) (page_folio(p)->mapping)
#define kmap_local_page(p) ((p)->data)
#define kunmap_local(p) ((void)(p))
#define mapping_set_error(mapping,error) ((void)(mapping),(void)(error))
#define page_folio(p) container_of(p,struct folio,page)
#define folio_mapping(f) ((f)->mapping)
#define folio_mapped(f) ((f)->page.mapped)
#define folio_maybe_dma_pinned(f) ((f)->page.pinned)
#define folio_get_private(f) ((f)->page.private)
#define folio_clear_uptodate(f) ((f)->page.uptodate=false)
#define folio_test_dirty(f) ((f)->page.dirty)
#define folio_test_reclaim(f) ((void)(f),false)
#define folio_clear_reclaim(f) ((void)(f))
#define folio_test_set_dirty(f) __atomic_exchange_n(&(f)->page.dirty,true,__ATOMIC_RELAXED)
static inline void folio_attach_private(struct folio *f,void *p) { assert(!f->page.private);f->page.private=p;f->page.refs++; }
static inline void folio_detach_private(struct folio *f) { assert(f->page.private);f->page.private=NULL;f->page.refs--; }
static inline bool clear_page_dirty_for_io(struct page *p) { bool d=p->dirty;p->dirty=false;return d; }
#define mapping_exiting(m) ((m)->exiting)
#define file_inode(f) ((f)->inode)
static inline struct inode *igrab(struct inode *i) { i->refs++;return i; }
static inline void iput(struct inode *i) { i->refs--; }
static inline void unmap_mapping_range(struct address_space *m,int a,int b,int c) { (void)m;(void)a;(void)b;(void)c; }
static inline int invalidate_inode_pages2(struct address_space *m) { return m->exiting?-EBUSY:0; }
static inline bool noop_dirty_folio(struct address_space *m,struct folio *f) { (void)m;return !f->page.dirty; }
static inline bool folio_mark_dirty(struct folio *f) { return folio_test_set_dirty(f); }
static inline bool set_page_dirty(struct page *p) { bool old=p->dirty;p->dirty=true;return !old; }
#define PAGE_SIZE 4096U
typedef u32 kuid_t;
typedef u32 kgid_t;
struct group_info { unsigned ngroups;kgid_t gid[HFS_GROUPS_MAX]; };
struct cred { struct user_namespace *user_ns;u32 fsuid,fsgid;struct group_info *group_info;unsigned refs;bool heap_owned; };
extern const struct cred *primitive_current_cred;
extern const struct cred *primitive_real_cred;
#define current_cred() (primitive_current_cred)
#define current_real_cred() (primitive_real_cred)
const struct cred *primitive_get_current_cred(void);
#define get_current_cred() primitive_get_current_cred()
#define from_kuid(ns,uid) ((void)(ns),(uid))
#define from_kgid(ns,gid) ((void)(ns),(gid))
#define uid_valid(uid) ((uid)!=U32_MAX)
#define gid_valid(gid) ((gid)!=U32_MAX)
static inline int atomic_read(const atomic_t *value) { return atomic_load(value); }
/* ml4: wj4's hfs_inode.view_vmas count (hfs_view.c), with the kernel's
 * ordering of each operation; wj4 updated only tests/view/compat.h, so this
 * consumer no longer compiled. */
static inline void atomic_inc(atomic_t *value) { atomic_fetch_add(value,1); }
/* 9n4: hfs_retire's full barrier before the retirement generation's increment. */
#define smp_mb__before_atomic() atomic_thread_fence(memory_order_seq_cst)
static inline int atomic_read_acquire(const atomic_t *value) { return atomic_load_explicit(value,memory_order_acquire); }
static inline int atomic_dec_return_release(atomic_t *value) { return atomic_fetch_sub_explicit(value,1,memory_order_release)-1; }
/* 6m4: hfs_retire_shared's pin array and pin release. */
#define kmalloc_array(n,s,g) kcalloc(n,s,g)
static inline bool atomic_dec_and_test(atomic_t *value) { return atomic_fetch_sub(value,1)==1; }
void p9_client_destroy(struct p9_client *);
const struct cred *primitive_get_cred(const struct cred *);
void primitive_put_cred(const struct cred *);
#define get_cred(c) primitive_get_cred(c)
#define put_cred(c) primitive_put_cred(c)
static inline struct device *get_device(struct device *d) { if(d)d->references++;return d; }
static inline void put_device(struct device *d) { if(d){assert(d->references);d->references--;} }
int p9_client_hfs_exchange(struct p9_client *,u16,u8,u8,u64,u32,const void *,u32,void *,u32 *);
int p9_client_hfs_virtio_identity(struct p9_client *,struct device **,char *,size_t,char *,size_t);
#endif
