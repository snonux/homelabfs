/* SPDX-License-Identifier: GPL-2.0-only */
/* et4 (kt4, zq3-r28 R28-1): prepaid cleanup units, the claim window, the
 * cleanup profile's 5-slot package and the per-mount overflow pool
 * (docs/design/et4-cleanup-reserves.md). Included by consumer.c after
 * slot_command, so the 8r4 free/miss watch (slot_watch, slot_frees,
 * slot_misses, slot_listed) is available.
 *
 * Every count is read from the actual provider ledger and the session; no
 * constant is trusted that the code under test also uses, except where a
 * check is about that constant (the unit's 7 slots and 2 Received).
 */

/* et4 review (kt4 round 2): the actual LOOKUP grant path and inode lifetime
 * (inode.inc: hfs_lookup_once, hfs_object_ino, hfs_inode_get,
 * hfs_inode_get_fail, hfs_evict_inode, hfs_free_inode), for the put sites
 * P1 to P5 and hfs_free_inode's RCU rule (M34). Only the VFS primitives
 * around them are fixtures: iget5_locked (an inode cache of hfs_inodes, or
 * NULL on request), iget_failed and the final iput (eviction, then
 * hfs_free_inode as an RCU callback: primitive_in_rcu), hfs_begin/hfs_end
 * (the actual hfs_capture), hfs_dcap_write (the parent dentry's grant) and
 * hfs_attr_install (success, or a chosen error). */
#ifndef ERR_PTR
#define ERR_PTR(err) ((void *)(intptr_t)(err))
#endif
#define I_NEW 8UL
struct inode_operations { int unused; };
struct file_operations { int unused; };
const struct inode_operations hfs_dir_iops,hfs_file_iops,hfs_symlink_iops;
const struct file_operations hfs_file_fops,hfs_dir_fops;
struct qstr { const unsigned char *name; u32 len; };
/* at4: d_fsdata (the dentry's own PATH grant), d_lock, d_inode and d_op are
 * what the actual dentry code reads and writes (dentry.inc: hfs_d_iput,
 * hfs_lookup, at4_dcap_write); cap is the parent grant this file's
 * hfs_dcap_write fixture writes. bt4: d_delete is the operation dput asks
 * whether to keep an unused dentry cached (bt4_test.inc models that dput). */
struct dentry;
struct dentry_operations {
 int (*d_revalidate)(struct dentry *,unsigned int);
 int (*d_delete)(const struct dentry *);
 void (*d_iput)(struct dentry *,struct inode *);
 void (*d_release)(struct dentry *);
};
struct dentry { struct qstr d_name; struct dentry *d_parent; struct hfs_cap *cap; void *d_fsdata; spinlock_t d_lock;
 struct inode *d_inode; const struct dentry_operations *d_op; };
static inline unsigned long full_name_hash(const void *salt,const unsigned char *name,unsigned int len) {
 unsigned long hash=0;(void)salt;while(len--)hash=hash*31+*name++;return hash;
}
static int et4_attr_err;static bool et4_iget_null;
/* The type hfs_attr_install gives a new inode: a regular file, or a
 * directory while bt4_test.inc runs the actual hfs_mkdir, whose
 * hfs_namespace_install checks the type. */
static unsigned short et4_attr_mode=S_IFREG|0600;
/* hfs_inode_get registers a new inode with the session's view, which must
 * be LIVE (-ESTALE without a view; an UNBOUND one is -EAGAIN, and since z25
 * a view in a recall is waited for), while a call on a session with an
 * UNBOUND view fails -EAGAIN at its snapshot (hfs_call_prepare; z25: one in
 * a recall is waited for there too), and a LIVE one would stamp and check
 * the LOOKUP against a view target this harness has no lease for. So the
 * inode cases keep an unbound view aside (et4_view) and attach it, LIVE,
 * only from iget5_locked (a new inode) to hfs_attr_install (just after the
 * registration), and around eviction (the unregistration). z25's step arms
 * a recall for that window instead (z25_inode_recall, z25_test.inc). */
static struct hfs_view *et4_view;static int et4_view_phase;
static void et4_view_detach(struct hfs_session *session) {
 if(et4_view&&session->view==et4_view){et4_view->phase=et4_view_phase;session->view=NULL;}
}
/* z25: was the inode on the view's recall inventory when its attributes
 * were installed, that is, right after hfs_inode_get registered it? */
static bool et4_registered;
int hfs_attr_install(struct inode *inode,const struct hfs_json *json,int token) {
 (void)json;(void)token;
 et4_registered=!list_empty(&HFS_I(inode)->view_list);
 et4_view_detach(HFS_S(inode));
 if(et4_attr_err)return et4_attr_err;inode->i_mode=et4_attr_mode;return 0;
}
void hfs_dcap_write(struct hfs_buf *buf,struct dentry *dentry) { hfs_cap_write(buf,dentry->cap); }
int hfs_begin(struct inode *inode,bool mutation,struct hfs_cred **cred,void **cookie) {
 (void)mutation;*cookie=NULL;return hfs_capture(HFS_S(inode),&init_user_ns,cred);
}
void hfs_end(struct inode *inode,struct hfs_cred *cred,void *cookie) { (void)inode;(void)cookie;hfs_cred_free(cred); }
static void hfs_evict_inode(struct inode *inode);
static void hfs_free_inode(struct inode *inode);
/* bt4: 64 inodes, for the cached dentries of distinct names it measures. */
static struct hfs_inode *et4_inodes[64];
static struct inode *iget5_locked(struct super_block *sb,unsigned long hash,int (*test)(struct inode *,void *),
                                  int (*set)(struct inode *,void *),void *data) {
 unsigned i;(void)hash;
 if(et4_iget_null)return NULL;
 for(i=0;i<ARRAY_SIZE(et4_inodes);i++)
  if(et4_inodes[i]&&test(&et4_inodes[i]->inode,data)){et4_inodes[i]->inode.refs++;return &et4_inodes[i]->inode;}
 struct hfs_inode *node=calloc(1,sizeof(*node));assert(node);
 INIT_LIST_HEAD(&node->view_list);INIT_LIST_HEAD(&node->view_mmap_list);
 node->inode.i_sb=sb;node->inode.i_mapping=&node->inode.i_data;node->inode.i_state=I_NEW;node->inode.refs=1;
 assert(!pthread_mutex_init(&node->inode.i_lock,NULL));
 assert(!set(&node->inode,data));
 for(i=0;i<ARRAY_SIZE(et4_inodes)&&et4_inodes[i];i++);
 assert(i<ARRAY_SIZE(et4_inodes));et4_inodes[i]=node;
 if(et4_view){
  struct hfs_session *session=sb->s_fs_info;assert(!session->view);
  session->view=et4_view;et4_view_phase=et4_view->phase;
  /* z25: when armed (one shot), the view stays UNBOUND instead. */
  if(z25_inode_unbound)z25_inode_unbound=false;else et4_view->phase=HFS_VIEW_LIVE;
  z25_inode_recall(et4_view); /* z25: when armed, a recall is in progress instead */
 }
 return &node->inode;
}
static void unlock_new_inode(struct inode *inode) { inode->i_state&=~I_NEW; }
/* The last reference: the VFS evicts, then frees through RCU. */
static void et4_inode_final(struct inode *inode) {
 struct hfs_session *session=HFS_S(inode);bool attach=et4_view&&!session->view;
 for(unsigned i=0;i<ARRAY_SIZE(et4_inodes);i++)if(et4_inodes[i]==HFS_I(inode))et4_inodes[i]=NULL;
 if(attach)session->view=et4_view;
 hfs_evict_inode(inode);
 if(attach)session->view=NULL;
 primitive_in_rcu=true;hfs_free_inode(inode);primitive_in_rcu=false;
}
#define iget_failed(inode) et4_inode_final(inode)
#define clear_inode(inode) ((void)(inode))
#define truncate_inode_pages_final(mapping) ((void)(mapping))
#include "inode.inc"

/* The ordinary lane's use, as hfs_controlled_reserve_owned compares it. */
struct et4_lane { u32 slots, received; u64 bytes; };
static struct et4_lane et4_lane(void) {
 return (struct et4_lane){hfs_controlled_nr_credits-hfs_controlled_nr_control_credits,
  hfs_controlled_nr_received-hfs_controlled_nr_control_received,hfs_controlled_ordinary_used};
}
static bool et4_lane_equal(struct et4_lane a,struct et4_lane b) {
 return a.slots==b.slots&&a.received==b.received&&a.bytes==b.bytes;
}

/* G11 on one session, checked after every et4 step. */
static void et4_window_check(struct hfs_session *s) {
 mutex_lock(&s->lock);
 assert(s->nr_requests+s->window_units<=HFS_CLAIM_WINDOW);
 mutex_unlock(&s->lock);
}

/* One idle unit's charge, from its own credits: the record, the package
 * parent (capacity + struct + record) and its slot_limit children. */
static struct et4_lane et4_unit_charge(const struct hfs_cleanup_unit *unit) {
 const struct hfs_controlled_credit *record=unit->reservation,*parent=unit->completion->reservation;
 struct et4_lane charge={2U+unit->completion->slot_limit,unit->completion->received_limit,record->bytes+parent->bytes};
 for(u32 i=0;i<unit->completion->slot_limit;i++)
  charge.bytes+=((const struct hfs_controlled_credit *)unit->completion->slots[i])->bytes;
 return charge;
}

/* The design's figure (3.3, appendix A), from the formulas the kernel uses. */
static u64 et4_unit_bytes(void) {
 return HFS_CLEANUP_REQUEST_BYTES+sizeof(struct hfs_controlled_credit)+
  hfs_completion_cleanup_capacity()+sizeof(struct hfs_completion)+sizeof(struct hfs_controlled_credit)+
  HFS_CLEANUP_SLOTS*(1ULL+sizeof(struct hfs_controlled_credit));
}

/* Watch one unit's seven credits and its package for exactly-once frees:
 * slot_frees counts each free of a watched address and slot_misses each
 * release that finds no credit (release_miss_hook). Counting the frees of
 * the exact addresses, with ASan's quarantine keeping them from coming back
 * during a case, and the misses of stale releases makes the check
 * independent of address reuse. */
static unsigned et4_watch(const struct hfs_cleanup_unit *unit) {
 unsigned n=0;
 memset(slot_watch,0,sizeof(slot_watch));memset(slot_frees,0,sizeof(slot_frees));memset(slot_misses,0,sizeof(slot_misses));
 slot_watch[n++]=unit->reservation;slot_watch[n++]=unit->completion->reservation;slot_watch[n++]=unit->completion;
 for(u32 i=0;i<unit->completion->slot_limit;i++)slot_watch[n++]=unit->completion->slots[i];
 return n;
}
static void et4_watched_once(unsigned n) {
 for(unsigned i=0;i<n;i++){assert(slot_frees[i]==1&&!slot_misses[i]);if(i!=2)assert(!slot_listed(slot_watch[i]));slot_watch[i]=NULL;}
}

/* Fill the ordinary lane with one kind of pressure (slots, received, bytes,
 * all) so that no further charge of that kind fits. et4_unfill returns it. */
static void *et4_filler[4096];static bool et4_filler_received[4096];static unsigned et4_nr_filler;
static void et4_fill(struct hfs_session *s,const char *kind) {
 bool all=!strcmp(kind,"all"),slots=all||!strcmp(kind,"slots"),received=all||!strcmp(kind,"received"),bytes=all||!strcmp(kind,"bytes");
 void *probe=NULL;
 assert(slots||received||bytes);
 if(bytes){
  u64 remaining=hfs_controlled_registry->budget.ordinary_bytes-hfs_controlled_ordinary_used;
  assert(remaining>sizeof(struct hfs_controlled_credit)&&et4_nr_filler<ARRAY_SIZE(et4_filler));
  et4_filler_received[et4_nr_filler]=false;
  assert(!hfs_controlled_reserve(s,remaining-sizeof(struct hfs_controlled_credit),false,&et4_filler[et4_nr_filler++]));
  assert(hfs_controlled_reserve(s,1,false,&probe)==-ENOSPC&&!probe);
 }
 while(received&&et4_nr_filler<ARRAY_SIZE(et4_filler)&&!hfs_controlled_received_reserve(s,1,false,&et4_filler[et4_nr_filler]))
  et4_filler_received[et4_nr_filler++]=true;
 while(slots&&et4_nr_filler<ARRAY_SIZE(et4_filler)&&!hfs_controlled_reserve(s,1,false,&et4_filler[et4_nr_filler]))
  et4_filler_received[et4_nr_filler++]=false;
 if(received&&!bytes)assert(hfs_controlled_received_reserve(s,1,false,&probe)==-ENOSPC&&!probe);
 if(slots&&!bytes)assert(hfs_controlled_reserve(s,1,false,&probe)==-ENOSPC&&!probe);
}
static void et4_unfill(struct hfs_session *s) {
 while(et4_nr_filler){
  et4_nr_filler--;
  if(et4_filler_received[et4_nr_filler])hfs_controlled_received_release(s,et4_filler[et4_nr_filler]);
  else hfs_controlled_unreserve(s,et4_filler[et4_nr_filler]);
 }
}

/* T13 (M20-M23): one 5-slot, 2-Received cleanup package closed with plain
 * and Received children alive, as slot_close_case does for 16-slot
 * packages. A definite close keeps the parent and one credit per child,
 * Received slots only for Received children or once the 3 plain slots run
 * out; an uncertain one keeps all 5. The package's own sixth child is
 * refused -ENOSPC with no counter change (hfs_completion_reserve_own); the
 * public hfs_completion_reserve borrows it from the overflow pool instead,
 * which is idle again after its release. */
static void et4_package_case(struct hfs_session *session,u32 plain,u32 received,bool uncertain) {
 u32 total=plain+received,spare=HFS_CLEANUP_SLOTS-HFS_CLEANUP_RECEIVED;
 struct et4_lane before=et4_lane();struct hfs_completion *completion=NULL;void *children[HFS_CLEANUP_SLOTS],*late=NULL;
 assert(!hfs_completion_new_cleanup(session,&completion)&&completion);
 assert(completion->slot_limit==HFS_CLEANUP_SLOTS&&completion->received_limit==HFS_CLEANUP_RECEIVED&&completion->cleanup);
 assert(completion->body==HFS_CLEANUP_BODY_MAX&&completion->command==HFS_CLEANUP_COMMAND_MAX&&!completion->control);
 struct et4_lane charged=et4_lane();
 assert(charged.slots==before.slots+1+HFS_CLEANUP_SLOTS&&charged.received==before.received+HFS_CLEANUP_RECEIVED);
 for(u32 i=HFS_CLEANUP_SLOTS;i<HFS_COMPLETION_SLOTS;i++)assert(!completion->slots[i]);
 for(u32 i=0;i<total;i++)assert(!hfs_completion_reserve(completion,1,i>=plain,&children[i])&&((struct hfs_controlled_credit *)children[i])->completion==completion);
 if(total==HFS_CLEANUP_SLOTS){
  struct et4_lane full=et4_lane();u32 slots=completion->nr_slots;u64 used=completion->used;
  struct hfs_completion *pool=session->cleanup_overflow;void *borrowed=NULL;
  assert(hfs_completion_reserve_own(completion,1,false,&late)==-ENOSPC&&!late);
  assert(et4_lane_equal(full,et4_lane())&&completion->nr_slots==slots&&completion->used==used);
  assert(pool&&hfs_completion_idle(pool));
  assert(!hfs_completion_reserve(completion,1,false,&borrowed)&&((struct hfs_controlled_credit *)borrowed)->completion==pool);
  assert(pool->nr_slots==1&&completion->nr_slots==slots&&et4_lane_equal(full,et4_lane()));
  hfs_controlled_unreserve(session,borrowed);assert(hfs_completion_idle(pool));
 }
 /* With both Received slots used, a third Received child is refused even
  * while plain slots remain. */
 if(received==HFS_CLEANUP_RECEIVED&&total<HFS_CLEANUP_SLOTS)
  assert(hfs_completion_reserve_own(completion,1,true,&late)==-ENOSPC&&!late);
 if(uncertain)hfs_completion_uncertain(completion);
 for(u32 i=0;i<HFS_COMPLETION_SLOTS;i++){slot_watch[i]=i<HFS_CLEANUP_SLOTS?completion->slots[i]:NULL;slot_frees[i]=slot_misses[i]=0;}
 for(u32 i=0;i<HFS_CLEANUP_SLOTS;i++)assert(slot_watch[i]);
 hfs_completion_close(completion);
 for(u32 i=0;i<HFS_CLEANUP_SLOTS;i++)assert(!slot_misses[i]);
 if(total){
  u32 kept=uncertain?HFS_CLEANUP_SLOTS:total,kept_received=uncertain?HFS_CLEANUP_RECEIVED:received+(plain>spare?plain-spare:0),left=0;
  struct et4_lane closed=et4_lane();
  assert(closed.slots==before.slots+1+kept&&closed.received==before.received+kept_received);
  for(u32 i=0;i<HFS_CLEANUP_SLOTS;i++){
   if(completion->slots[i]){left++;assert(completion->slots[i]==slot_watch[i]&&slot_listed(slot_watch[i])&&!slot_frees[i]);}
   else assert(!slot_listed(slot_watch[i])&&slot_frees[i]==1);
  }
  for(u32 i=HFS_CLEANUP_SLOTS;i<HFS_COMPLETION_SLOTS;i++)assert(!completion->slots[i]);
  assert(left==kept);
  assert(hfs_completion_reserve(completion,1,false,&late)==-ESTALE&&!late);
 }
 for(u32 i=0;i<total;i++){
  if(i<plain)hfs_controlled_unreserve(session,children[i]);
  else hfs_controlled_received_release(session,children[i]);
 }
 for(u32 i=0;i<HFS_CLEANUP_SLOTS;i++){assert(slot_frees[i]==1&&!slot_misses[i]);slot_watch[i]=NULL;}
 assert(et4_lane_equal(before,et4_lane()));
}
static void et4_package_cases(struct hfs_session *session) {
 for(u32 total=0;total<=HFS_CLEANUP_SLOTS;total++)
  for(u32 received=0;received<=HFS_CLEANUP_RECEIVED&&received<=total;received++){
   et4_package_case(session,total-received,received,false);
   if(total)et4_package_case(session,total-received,received,true);
  }
}

/* One unit: charge, account and put, each credit freed exactly once, the
 * window and the lane back to the exact baseline. Returns the charge. */
static struct et4_lane et4_unit_roundtrip(struct hfs_session *s) {
 struct et4_lane before=et4_lane();u32 units=s->window_units;struct hfs_cleanup_unit *unit=NULL;
 assert(!hfs_cleanup_reserve_new(s,1,&unit)&&unit&&unit->session==s);
 struct et4_lane charge=et4_unit_charge(unit),after=et4_lane();
 assert(after.slots==before.slots+charge.slots&&after.received==before.received+charge.received&&after.bytes==before.bytes+charge.bytes);
 assert(s->window_units==units+1&&hfs_completion_idle(unit->completion)&&!unit->completion->closed);
 unsigned n=et4_watch(unit);
 hfs_cleanup_reserve_put(unit);
 et4_watched_once(n);
 assert(et4_lane_equal(before,et4_lane())&&s->window_units==units);
 return charge;
}

/* T2 / P1 (M24): a grant whose units do not fit, by lane kind or by window,
 * is refused -ENOSPC with nothing charged: no unit, no window slot, no lane
 * change, no claim or cell. Three units (a CREATE) are all or none. */
static void et4_grant_refusals(struct fixture_session *f) {
 struct hfs_session *s=f->session;struct hfs_cleanup_unit *units[3];
 static const char *kinds[]={"slots","received","bytes"};
 for(unsigned k=0;k<ARRAY_SIZE(kinds);k++){
  et4_fill(s,kinds[k]);
  struct et4_lane before=et4_lane();u32 window=s->window_units;u64 claim=s->next_claim,cell=s->next_cell;
  assert(hfs_cleanup_reserve_new(s,3,units)==-ENOSPC&&!units[0]&&!units[1]&&!units[2]);
  struct hfs_description *description=NULL;
  assert(hfs_description_prepare(s,false,&description)==-ENOSPC&&!description);
  assert(et4_lane_equal(before,et4_lane())&&s->window_units==window&&s->next_claim==claim&&s->next_cell==cell);
  et4_unfill(s);
 }
 /* Room for exactly two units: a three-unit grant takes none. */
 {
  struct et4_lane one=et4_unit_roundtrip(s);void *pressure=NULL;
  package_pressure(s,2*one.bytes+one.bytes/2,&pressure);
  struct et4_lane before=et4_lane();u32 window=s->window_units;
  assert(hfs_cleanup_reserve_new(s,3,units)==-ENOSPC&&!units[0]&&!units[1]&&!units[2]);
  assert(et4_lane_equal(before,et4_lane())&&s->window_units==window);
  assert(!hfs_cleanup_reserve_new(s,2,units)&&units[0]&&units[1]);
  hfs_cleanup_reserve_put(units[0]);hfs_cleanup_reserve_put(units[1]);
  assert(et4_lane_equal(before,et4_lane())&&s->window_units==window);
  hfs_controlled_unreserve(s,pressure);
 }
 /* The window: with nr_requests + window_units at HFS_CLAIM_WINDOW - 1, a
  * unit (which needs room for its grant's own request too) is refused, and
  * after a put the same charge fits. */
 {
  u32 window=s->window_units,room;struct hfs_cleanup_unit *held[HFS_CLAIM_WINDOW];unsigned nr=0;
  for(;;){
   mutex_lock(&s->lock);room=HFS_CLAIM_WINDOW-s->nr_requests-s->window_units;mutex_unlock(&s->lock);
   if(room<=2)break;
   assert(nr<ARRAY_SIZE(held)&&!hfs_cleanup_reserve_new(s,1,&held[nr])&&held[nr]);nr++;et4_window_check(s);
  }
  struct et4_lane before=et4_lane();
  if(room==2){assert(!hfs_cleanup_reserve_new(s,1,&held[nr])&&held[nr]);nr++;}
  et4_window_check(s);
  assert(hfs_cleanup_reserve_new(s,1,units)==-ENOSPC&&!units[0]);
  assert(s->nr_requests+s->window_units==HFS_CLAIM_WINDOW-1);
  hfs_cleanup_reserve_put(held[--nr]);
  assert(!hfs_cleanup_reserve_new(s,1,units)&&units[0]);hfs_cleanup_reserve_put(units[0]);
  while(nr)hfs_cleanup_reserve_put(held[--nr]);
  (void)before;
  assert(s->window_units==window);
 }
}

/* et4 admission matrix (4.4, G11): a prepaid cleanup is refused before
 * numbering on a closing (-ESTALE) or blocked (-EHOSTDOWN) session and
 * needs no window slot; every other numbering needs one (-HFS_EWINDOW). */
static void et4_admission_matrix(struct fixture_session *f) {
 struct hfs_session *s=f->session;struct hfs_allocation_waiter me;bool wait;
 INIT_LIST_HEAD(&me.list);
 mutex_lock(&s->lock);
 u32 units=s->window_units;
 assert(!hfs_call_admit_locked(s,true,true,true,&me,&wait)&&!wait);
 assert(!hfs_call_admit_locked(s,false,false,false,&me,&wait));
 s->blocked=true;
 assert(hfs_call_admit_locked(s,true,true,true,&me,&wait)==-EHOSTDOWN&&!wait);
 assert(!hfs_call_admit_locked(s,true,true,false,&me,&wait)); /* today's control admission */
 s->blocked=false;s->closing=true;
 assert(hfs_call_admit_locked(s,true,true,true,&me,&wait)==-ESTALE&&!wait);
 s->closing=false;
 s->window_units=HFS_CLAIM_WINDOW-s->nr_requests;
 assert(hfs_call_admit_locked(s,false,false,false,&me,&wait)==-HFS_EWINDOW&&!wait);
 assert(hfs_call_admit_locked(s,true,true,false,&me,&wait)==-HFS_EWINDOW);
 assert(!hfs_call_admit_locked(s,true,true,true,&me,&wait));
 s->window_units=units;
 mutex_unlock(&s->lock);
}

/* P6/P7 (M29, M30): a description discarded with its units returns both;
 * one whose RELEASE unit was used returns its CLOSE unit. P8 (M31): a
 * capture refused after its candidate was charged (the race-loser path at
 * unlock) returns the candidate's unit. P11: a flush refused before
 * numbering gives the CLOSE unit back to the description. */
static void et4_put_sites(struct fixture_session *f) {
 struct hfs_session *s=f->session;struct et4_lane before=et4_lane();u32 window=s->window_units;
 struct hfs_description *description=NULL;
 assert(!hfs_description_prepare(s,false,&description)&&description->close_unit&&description->release_unit);
 assert(s->window_units==window+2);
 hfs_description_discard(s,description);
 assert(et4_lane_equal(before,et4_lane())&&s->window_units==window);
 /* P7: the RELEASE unit already gone (as after a release), the CLOSE unit
  * unused (the last exiting thread skipped hfs_flush). */
 assert(!hfs_description_prepare(s,false,&description));
 struct hfs_cleanup_unit *release=description->release_unit;description->release_unit=NULL;
 hfs_cleanup_reserve_put(release);
 unsigned n=et4_watch(description->close_unit);
 hfs_description_discard(s,description);
 et4_watched_once(n);
 assert(et4_lane_equal(before,et4_lane())&&s->window_units==window);
 /* P8: a new process refused at the identity limit after its candidate
  * charged the unit, returned after processes_lock. */
 {
  struct hfs_cred *captured=NULL;u32 processes=s->nr_processes;
  struct pid other={.number=900,.refs=1};struct pid *saved=primitive_current_task.pid;
  primitive_current_task.pid=&other;s->nr_processes=HFS_IDENTITIES_MAX;
  struct et4_lane mark=et4_lane();
  assert(hfs_capture(s,&init_user_ns,&captured)==-ENOSPC&&!captured);
  assert(et4_lane_equal(mark,et4_lane())&&s->window_units==window);
  s->nr_processes=processes;primitive_current_task.pid=saved;
 }
 /* P11: an uncertain allocation fence refuses the flush at once (-EAGAIN,
  * before numbering); the CLOSE unit is back on the description. */
 {
  struct inode inode={.i_sb=&f->super};struct hfs_request owner={.session=s};
  assert(!hfs_description_prepare(s,false,&description));
  struct hfs_cap *cap=calloc(1,sizeof(*cap));const char *json="{\"kind\":\"DESCRIPTION\"}";
  assert(cap&&!hfs_json_parse(json,strlen(json),&cap->json));description->cap=cap;
  struct file file={.inode=&inode,.private_data=description};struct hfs_cleanup_unit *close=description->close_unit;
  if(list_empty(&s->processes)){primitive_process_uuid=f->credential.process;primitive_process_uuid_pending=true;}
  struct hfs_cred *captured=NULL;assert(!hfs_capture(s,&init_user_ns,&captured));hfs_cred_free(captured);
  u64 claim=s->next_claim,cell=s->next_cell;u32 units=s->window_units;
  s->allocation_pending=&owner;s->allocation_uncertain=true;
  assert(hfs_flush(&file,NULL)==-EAGAIN);
  s->allocation_pending=NULL;s->allocation_uncertain=false;
  assert(description->close_unit==close&&s->window_units==units&&s->next_claim==claim&&s->next_cell==cell&&!s->blocked);
  hfs_description_discard(s,description);
 }
}

/* T7 (D8), the guest's half: a cleanup result must have the closed shape
 * (hfs_result_closed, checked by hfs_request_run for cleanup requests); any
 * non-empty data, count, attributes, capacity, capability or entry is a
 * protocol error. The reply cap itself is the package's body
 * (HFS_CLEANUP_BODY_MAX, et4_package_case). */
static void et4_closed_results(void) {
 static const char *const open[]={
  "{\"attributes\":null,\"capabilities\":[],\"capacity\":null,\"count\":0,\"data\":\"00\",\"entries\":[]}",
  "{\"attributes\":null,\"capabilities\":[],\"capacity\":null,\"count\":1,\"data\":\"\",\"entries\":[]}",
  "{\"attributes\":{},\"capabilities\":[],\"capacity\":null,\"count\":0,\"data\":\"\",\"entries\":[]}",
  "{\"attributes\":null,\"capabilities\":[],\"capacity\":{},\"count\":0,\"data\":\"\",\"entries\":[]}",
  "{\"attributes\":null,\"capabilities\":[{}],\"capacity\":null,\"count\":0,\"data\":\"\",\"entries\":[]}",
  "{\"attributes\":null,\"capabilities\":[],\"capacity\":null,\"count\":0,\"data\":\"\",\"entries\":[{}]}",
 };
 const char *closed="{\"attributes\":null,\"capabilities\":[],\"capacity\":null,\"count\":0,\"data\":\"\",\"entries\":[]}";
 struct hfs_json *json=NULL;
 assert(!hfs_json_parse(closed,strlen(closed),&json)&&hfs_result_closed(json));hfs_json_free(json);
 for(unsigned i=0;i<ARRAY_SIZE(open);i++){
  json=NULL;assert(!hfs_json_parse(open[i],strlen(open[i]),&json)&&!hfs_result_closed(json));hfs_json_free(json);
 }
}

/* Interleaving (9.2, "hfs_retire freeing a cleanup request vs a late
 * borrower"): 8r4's two close/reserve windows (slot_close_races) on a 5-slot
 * cleanup package. A late reserve on a closing or closed cleanup package
 * fails -ESTALE and never falls back to the overflow pool, which borrows
 * only on -ENOSPC; the pool stays idle and the lane exact. */
static void et4_close_races(struct hfs_session *session) {
 struct et4_lane before=et4_lane();struct hfs_completion *pool=session->cleanup_overflow;
 for(int received=0;received<2;received++){
  void *credit=NULL;
  assert(!hfs_completion_new_cleanup(session,&slot_race));
  slot_hook=slot_race_close;slot_hook_count=1;
  assert(hfs_completion_reserve(slot_race,1,received,&credit)==-ESTALE&&!credit);
  assert(!slot_hook_count&&!slot_hook);
  assert(slot_race_seen.slots==before.slots+2+hfs_controlled_nr_control_credits&&
         slot_race_seen.received==before.received+(u32)received+hfs_controlled_nr_control_received);
  assert(et4_lane_equal(before,et4_lane())&&hfs_completion_idle(pool));
 }
 void *child=NULL;
 assert(!hfs_completion_new_cleanup(session,&slot_race));
 assert(!hfs_completion_reserve(slot_race,1,false,&child));
 slot_race_err=1;slot_hook=slot_race_reserve;slot_hook_count=1;
 hfs_completion_close(slot_race);
 assert(!slot_hook_count&&!slot_hook&&slot_race_err==-ESTALE&&hfs_completion_idle(pool));
 hfs_controlled_unreserve(session,child);
 assert(et4_lane_equal(before,et4_lane())&&hfs_completion_idle(pool));
 slot_race=NULL;
}

/* Interleaving (9.2, "two captures racing for one process", P8, M31): a
 * second capture by the same new process runs while the first allocates its
 * candidate (the first's unit is charged after that allocation). The second
 * publishes the process with its unit; the first then loses the race and
 * puts its own unit after processes_lock. One process and one unit remain. */
static struct fixture_session *et4_race_fixture;
static struct hfs_cred *et4_race_cred;static int et4_race_err;
static void et4_capture_race_hook(size_t length) {
 if(length!=sizeof(struct hfs_process))return;
 et4_allocation_hook=NULL;
 et4_race_err=hfs_capture(et4_race_fixture->session,&init_user_ns,&et4_race_cred);
}
static void et4_capture_race(struct fixture_session *f) {
 struct hfs_session *s=f->session;struct hfs_cred *first=NULL;
 struct pid racer={.number=901,.refs=1};struct pid *saved=primitive_current_task.pid;
 primitive_current_task.pid=&racer;
 u32 units=s->window_units,processes=s->nr_processes;
 et4_race_fixture=f;et4_race_cred=NULL;et4_race_err=1;et4_allocation_hook=et4_capture_race_hook;
 assert(!hfs_capture(s,&init_user_ns,&first)&&first);
 assert(!et4_allocation_hook&&!et4_race_err&&et4_race_cred);
 struct hfs_process *process=hfs_process_find(s,&racer);
 assert(process&&process->exit_unit&&s->nr_processes==processes+1&&s->window_units==units+1);
 assert(uuid_equal(&first->process,&process->id)&&uuid_equal(&et4_race_cred->process,&process->id));
 hfs_cred_free(first);hfs_cred_free(et4_race_cred);
 primitive_current_task.pid=saved;
}

/* Interleaving (9.2, "overflow pool: two gap borrowers and one uncertain
 * borrower"): three cleanup packages with every own slot used borrow from
 * the pool, two a gap row (2 x HFS_CLEANUP_PAYLOAD_MAX, plain, as
 * hfs_controlled_resolve_gap reserves it) and one a retained reply copy (a
 * Received credit of HFS_CLEANUP_BODY_MAX). Then further gap borrowers
 * until the pool refuses: the refusal is -ENOSPC with no counter change (the
 * next retirement round retries), and after one borrower returns, the same
 * borrow succeeds. The pool is idle at the end. The count that fit is
 * logged (section 6 says "at least 3 borrowers at once"). */
static void et4_pool_borrowers(struct hfs_session *session) {
 struct hfs_completion *pool=session->cleanup_overflow,*packages[3];void *own[3][HFS_CLEANUP_SLOTS],*borrowed[32];
 struct et4_lane before=et4_lane();unsigned n=0;
 assert(pool&&hfs_completion_idle(pool));
 for(unsigned i=0;i<3;i++){
  assert(!hfs_completion_new_cleanup(session,&packages[i]));
  for(u32 j=0;j<HFS_CLEANUP_SLOTS;j++)assert(!hfs_completion_reserve_own(packages[i],1,j>=HFS_CLEANUP_SLOTS-HFS_CLEANUP_RECEIVED,&own[i][j]));
 }
 for(unsigned i=0;i<2;i++){
  assert(!hfs_completion_reserve(packages[i],2ULL*HFS_CLEANUP_PAYLOAD_MAX,false,&borrowed[n]));
  assert(((struct hfs_controlled_credit *)borrowed[n++])->completion==pool);
 }
 assert(!hfs_completion_reserve(packages[2],HFS_CLEANUP_BODY_MAX,true,&borrowed[n]));
 assert(((struct hfs_controlled_credit *)borrowed[n++])->completion==pool);
 for(;;){
  struct et4_lane full=et4_lane();u32 slots=pool->nr_slots,received=pool->nr_received;u64 used=pool->used;void *late=NULL;
  assert(n<ARRAY_SIZE(borrowed));
  int err=hfs_completion_reserve(packages[n%3],2ULL*HFS_CLEANUP_PAYLOAD_MAX,false,&late);
  if(err){
   assert(err==-ENOSPC&&!late&&et4_lane_equal(full,et4_lane())&&pool->nr_slots==slots&&pool->nr_received==received&&pool->used==used);
   break;
  }
  borrowed[n++]=late;
 }
 fprintf(stderr,"et4 overflow pool: 2 gap borrowers, 1 uncertain borrower and %u more gap borrowers fit; the next got -ENOSPC\n",n-3);
 hfs_controlled_unreserve(session,borrowed[--n]);
 assert(!hfs_completion_reserve(packages[n%3],2ULL*HFS_CLEANUP_PAYLOAD_MAX,false,&borrowed[n]));n++;
 while(n--){
  if(n==2)hfs_controlled_received_release(session,borrowed[n]);
  else hfs_controlled_unreserve(session,borrowed[n]);
 }
 assert(hfs_completion_idle(pool));
 for(unsigned i=0;i<3;i++){
  hfs_completion_close(packages[i]);
  for(u32 j=0;j<HFS_CLEANUP_SLOTS;j++){
   if(j>=HFS_CLEANUP_SLOTS-HFS_CLEANUP_RECEIVED)hfs_controlled_received_release(session,own[i][j]);
   else hfs_controlled_unreserve(session,own[i][j]);
  }
 }
 assert(et4_lane_equal(before,et4_lane())&&hfs_completion_idle(pool));
}

static void et4_unit_regression(struct fixture_session *f) {
 struct hfs_session *s=f->session;
 fixture_set_current(f);
 struct et4_lane charge=et4_unit_roundtrip(s);
 assert(charge.slots==2U+HFS_CLEANUP_SLOTS&&charge.received==HFS_CLEANUP_RECEIVED&&charge.bytes==et4_unit_bytes());
 fprintf(stderr,"et4 unit charge: %u slots, %u Received, %llu bytes\n",charge.slots,charge.received,(unsigned long long)charge.bytes);
 et4_package_cases(s);
 et4_closed_results();
 et4_admission_matrix(f);
 et4_grant_refusals(f);
 et4_put_sites(f);
 et4_close_races(s);
 et4_capture_race(f);
 et4_pool_borrowers(s);
}

static void et4_regressions(struct fixture_session *f) {
 bool passed=regression_child("et4-units",et4_unit_regression,f);
 assert(passed);
 fprintf(stderr,"PASS: et4 units: exact charge and exactly-once put, 5-slot package close cases and sixth-child refusal (T13), closed cleanup results (D8), admission matrix, grant refusals by lane kind and window (T2), put sites P1 P6 P7 P8 P11, cleanup-package close races, capture race (P8), overflow-pool borrowers\n");
}

/* Host-driven verbs. */
static struct hfs_forget *et4_tokens[2][64];
static struct hfs_json *et4_stall[2];

/* GRANT_TOKEN n <LOOKUP args>: hfs_lookup_once's charge order on the
 * harness: the FORGET unit before LOOKUP is numbered, then the forget
 * record that hfs_inode_get would hold (with the unit moved in), and the
 * unit put on any failure (P1). */
static int et4_grant_token(struct fixture_session *f,unsigned n,const char *hex) {
 struct hfs_session *s=f->session;unsigned index=f-fixtures;struct hfs_cleanup_unit *unit=NULL;struct hfs_json *result=NULL;
 struct hfs_buf args={0};assert(n<ARRAY_SIZE(et4_tokens[0])&&!et4_tokens[index][n]&&index<2);
 assert(!hfs_args_init(&args));args.len=decode_hex(hex,args.data,args.cap);
 int err=hfs_cleanup_reserve_new(s,1,&unit);
 if(!err)err=hfs_call(s,"LOOKUP",&args,&f->credential,false,&result);
 if(!err){
  struct hfs_forget *forget=kzalloc(sizeof(*forget),GFP_KERNEL);assert(forget);
  assert(!hfs_reply_cap(s,result,"PATH",&forget->cap));
  forget->session=s;forget->count=1;forget->issuer=slot_issuer(f);forget->unit=unit;unit=NULL;
  mutex_lock(&s->lock);list_add_tail(&forget->list,&s->forgets);mutex_unlock(&s->lock);
  et4_tokens[index][n]=forget;hfs_result_adopt(s,result);
 }
 hfs_cleanup_reserve_put(unit);
 hfs_json_free(result);hfs_buf_free(&args);
 et4_window_check(s);
 return err;
}

/* Retire everything retirable (hfs_retire returns nonzero once nothing is
 * left). */
static void et4_settle(struct hfs_session *s) {
 for(unsigned i=0;i<16&&!hfs_retire(s);i++);
}
/* hfs_lookup_once adopts a LOOKUP result only for an installed inode (or an
 * ie4 move), so a failed hfs_inode_get leaves a PATH grant's result
 * unadopted, which stops retirement at it until session retirement. The
 * inode cases adopt such strays so that each case starts from a retired
 * session. */
static void et4_adopt_strays(struct hfs_session *s) {
 struct hfs_request *request;
 mutex_lock(&s->lock);
 list_for_each_entry(request,&s->requests,list)if(request->terminal&&!request->adopted&&!request->users)request->adopted=true;
 mutex_unlock(&s->lock);
}
static void et4_control_queue(struct hfs_session *s) {
 if(s->control)return;
 s->control=calloc(1,sizeof(*s->control));assert(s->control);
 INIT_WORK(&s->abandon_work,hfs_session_abandon_work);
}

/* INODE_SITES <name hex> (P1-P5, M1, M24-M28, M34): the actual
 * hfs_lookup_once on a real host LOOKUP, name an existing file under ROOT.
 * Each case ends with the window back at its baseline (a leaked unit keeps
 * its window slot) and, once retired, the lane exact. */
static struct inode *et4_teardown_inode;
static void et4_teardown_forget(struct fixture_session *f) {
 /* Interleaving (9.2, "teardown vs queued FORGET work"): the session is
  * closing when the queued FORGET runs; hfs_call_cleanup refuses it before
  * numbering (-ESTALE), so the record keeps its unit for hfs_session_free
  * (P9) and nothing is numbered or sent. */
 struct hfs_session *s=f->session;struct hfs_forget *forget=NULL;
 u32 units=s->window_units,requests=s->nr_requests;u64 claim=s->next_claim,cell=s->next_cell;
 et4_inode_final(et4_teardown_inode);
 assert(s->control->count==1);
 forget=container_of(s->control->pending[0],struct hfs_forget,work);assert(forget->unit);
 s->closing=true;
 assert(primitive_step_queue(s->control));
 assert(forget->unit&&!list_empty(&forget->list)&&s->window_units==units&&s->nr_requests==requests);
 assert(s->next_claim==claim&&s->next_cell==cell);
}
/* One hfs_lookup_once on the case's dentry; a code other than want aborts
 * with both codes on stderr. */
#define ET4_LOOKUP(want,dentry,out) do{int got_=hfs_lookup_once(&dir,&(dentry),&cap,&(out));\
 if(got_!=(want)){fprintf(stderr,"et4 inode sites line %d: LOOKUP %s gave %d, want %d\n",__LINE__,#dentry,got_,(want));abort();}}while(0)
static void et4_inode_sites(struct fixture_session *f,const char *hex) {
 struct hfs_session *s=f->session;char name[64];size_t length=decode_hex(hex,name,sizeof(name)-1);name[length]=0;
 struct inode dir={.i_sb=&f->super};struct dentry parent={.cap=f->root};
 struct dentry present={.d_name={(const unsigned char *)name,(u32)length},.d_parent=&parent};
 struct dentry missing={.d_name={(const unsigned char *)"missing",7},.d_parent=&parent};
 struct hfs_cap *cap=NULL;struct inode *inode=NULL,*again=NULL;
 assert(f->root);
 /* An unbound view, as ADOPT_ROOT makes, kept aside (et4_view); only now,
  * so that the fixture's CREATE needed no lease. */
 assert(!s->view&&!et4_view&&!hfs_view_new_unbound(s)&&s->view);
 et4_view=s->view;s->view=NULL;
 et4_control_queue(s);
 hfs_cred_free(slot_issuer(f)); /* the process and its unit are in the baseline */
 et4_settle(s);
 u32 units=s->window_units,requests=s->nr_requests;struct et4_lane base=et4_lane();
 /* P1: NotFound. The unit was charged before the LOOKUP and is put. */
 ET4_LOOKUP(0,missing,inode);assert(!cap&&!inode);
 assert(s->window_units==units);et4_settle(s);
 assert(et4_lane_equal(base,et4_lane())&&s->nr_requests==requests);
 /* P1: the unit fits, the LOOKUP's own request does not: refused after the
  * charge, nothing numbered, the unit put. */
 et4_fill(s,"slots");
 for(unsigned i=0;i<10;i++){assert(et4_nr_filler&&!et4_filler_received[et4_nr_filler-1]);hfs_controlled_unreserve(s,et4_filler[--et4_nr_filler]);}
 {
  struct et4_lane mark=et4_lane();u64 claim=s->next_claim;
  ET4_LOOKUP(-ENOSPC,present,inode);assert(!cap&&!inode);
  assert(et4_lane_equal(mark,et4_lane())&&s->window_units==units&&s->next_claim==claim);
 }
 et4_unfill(s);
 /* P2: hfs_object_ino refuses (the identity table is full), before the
  * forget record exists: the unit is still the caller's, which puts it. */
 {
  u32 objects=s->nr_objects;s->nr_objects=HFS_IDENTITIES_MAX;
  ET4_LOOKUP(-ENOSPC,present,inode);assert(!cap&&!inode);
  s->nr_objects=objects;
 }
 assert(s->window_units==units);et4_adopt_strays(s);et4_settle(s);assert(et4_lane_equal(base,et4_lane()));
 /* P3: iget5_locked fails; hfs_inode_get puts the unit it moved into the
  * seed. */
 et4_iget_null=true;
 ET4_LOOKUP(-ENOMEM,present,inode);assert(!cap&&!inode);
 et4_iget_null=false;
 assert(s->window_units==units);et4_adopt_strays(s);et4_settle(s);assert(et4_lane_equal(base,et4_lane()));
 /* P5 through iget_failed: a new inode whose attributes are refused is
  * evicted at once; its seed record has no session yet, so hfs_evict_inode
  * frees it and puts its unit. */
 et4_attr_err=-ESTALE;
 ET4_LOOKUP(-ESTALE,present,inode);assert(!inode);
 et4_attr_err=0;
 assert(s->window_units==units);et4_adopt_strays(s);et4_settle(s);assert(et4_lane_equal(base,et4_lane()));
 /* z25: a new inode that meets an UNBOUND view has no recall to wait for.
  * The registration fails -EAGAIN at once, as before z25, now with its
  * line (the grep contract); the inode is evicted and its unit put. */
 {
  unsigned lines=primitive_note_lines;unsigned long start=jiffies;
  z25_inode_unbound=true;
  ET4_LOOKUP(-EAGAIN,present,inode);
  /* c35: three named asserts, so a failure says which part broke. The time
   * bound means "fails at once, not after the recall wait": an UNBOUND view
   * returns -EAGAIN from hfs_view_live_wait before hfs_view_enter_until.
   * The span also holds the real host LOOKUP (a -race Producer), which took
   * about 400 ms unloaded and 1.8 s on a busy host; the old 1000 ms bound
   * failed the r38 controlled_received run that way. A third of
   * HFS_VIEW_ENTER_WAIT_MS (10 s of 30 s) keeps the meaning with margin. */
  unsigned long elapsed=jiffies-start;
  fprintf(stderr,"et4 z25 unbound LOOKUP: -EAGAIN after %lu ms\n",elapsed);
  assert(!inode); /* hfs_lookup_once hands back no inode on an error */
  assert(!z25_inode_unbound); /* iget5_locked consumed the one shot */
  assert(elapsed<HFS_VIEW_ENTER_WAIT_MS/3); /* no recall wait was entered */
  assert(primitive_note_lines==lines+1&&z25_last_line("inode","inode-register-unbound",0));
  et4_view_detach(s);
 }
 assert(s->window_units==units);et4_adopt_strays(s);et4_settle(s);assert(et4_lane_equal(base,et4_lane()));
 /* Success (M1): the unit moves into the inode's forget record.
  * z25 (zq3-r34 R34-1, zq3-r37 R37-1): a recall's STOP landed while this
  * LOOKUP was in flight, so its new inode meets a view that is not LIVE.
  * The registration waits for the reopen and the LOOKUP succeeds; before
  * z25 it failed -EAGAIN at once (the LOOKUP "gave -11"), after the host
  * had answered it. */
 z25_inode_recall_ms=50;
 unsigned long z25_start=jiffies;
 ET4_LOOKUP(0,present,inode);assert(cap&&inode);
 assert(!z25_inode_recall_ms&&atomic_load(&z25_inode_reopen.reopened)&&jiffies-z25_start>=50);
 /* Review round 1: it did register after the wait (a wait that returned
  * without registering would leave the inode out of the next recall). */
 assert(et4_registered);
 z25_recall_join(&z25_inode_reopen);
 struct hfs_forget *forget=HFS_I(inode)->forget;
 assert(forget&&forget->unit&&forget->session==s&&forget->count==1&&s->window_units==units+1);
 hfs_cap_free(cap);cap=NULL; /* the dentry's grant */
 et4_settle(s);
 /* P4: the same object again, its attributes refused: the existing inode
  * keeps its record, the new seed's unit is put. */
 et4_attr_err=-ESTALE;
 ET4_LOOKUP(-ESTALE,present,again);assert(!again);
 et4_attr_err=0;
 assert(s->window_units==units+1&&HFS_I(inode)->forget==forget&&forget->unit&&inode->refs==1);
 et4_adopt_strays(s);et4_settle(s);
 /* P5's queued branch: the last reference queues FORGET with the unit and
  * the worker runs on it (nothing charged fresh); hfs_free_inode, an RCU
  * callback, then takes no mutex and puts nothing. */
 {
  struct et4_lane held=et4_lane();
  iput(inode);assert(!inode->refs&&!s->control->count);
  et4_inode_final(inode);
  assert(s->control->count==1&&s->control->pending[0]==&forget->work&&forget->unit);
  assert(primitive_step_queue(s->control)&&!s->blocked);
  assert(s->window_units==units&&s->nr_requests==requests+1);
  struct et4_lane after=et4_lane();
  assert(after.slots<=held.slots&&after.received<=held.received&&after.bytes<=held.bytes);
  et4_settle(s);assert(et4_lane_equal(base,et4_lane())&&s->window_units==units);
 }
 /* M34: a unit still on the chain when hfs_free_inode runs is a leak; the
  * RCU callback only WARNs (once) and never puts (a put takes
  * session->lock). */
 {
  struct hfs_inode *node=calloc(1,sizeof(*node));struct hfs_forget *leak=kzalloc(sizeof(*leak),GFP_KERNEL);
  assert(node&&leak&&!hfs_cleanup_reserve_new(s,1,&leak->unit)&&leak->unit);
  struct hfs_cleanup_unit *unit=leak->unit;struct et4_lane charged=et4_lane();
  node->forget=leak;
  primitive_warn_expected=true;primitive_warns=0;primitive_in_rcu=true;
  hfs_free_inode(&node->inode);
  primitive_in_rcu=false;primitive_warn_expected=false;
  assert(primitive_warns==1&&s->window_units==units+1&&et4_lane_equal(charged,et4_lane()));
  hfs_cleanup_reserve_put(unit);
  assert(et4_lane_equal(base,et4_lane())&&s->window_units==units);
 }
 /* Teardown vs queued FORGET, in a child (the session ends closing). */
 ET4_LOOKUP(0,present,inode);assert(cap&&inode);
 hfs_cap_free(cap);cap=NULL;et4_settle(s);
 iput(inode);et4_teardown_inode=inode;
 assert(regression_child("et4-teardown-forget",et4_teardown_forget,f));
 et4_inode_final(inode); /* the parent's copy of the inode */
 assert(primitive_step_queue(s->control)&&!s->blocked);et4_settle(s);
 assert(et4_lane_equal(base,et4_lane())&&s->window_units==units);
 s->view=et4_view;et4_view=NULL;
}

/* et4 sleep-hook races: the nested call runs in the first call's QUERY poll
 * (et4_query_again answers that QUERY's first FETCH with AGAIN, so the
 * first call sleeps there with its unit already moved and its allocation
 * fence clear). */
static struct fixture_session *et4_nested_fixture;
static int et4_nested_err;static bool et4_nested_ran;
static struct file *et4_nested_file;
static void et4_nested_flush(void) {
 et4_query_again=false;et4_nested_ran=true;
 et4_nested_err=hfs_flush(et4_nested_file,NULL);
}
static void et4_nested_release(void) {
 struct fixture_session *f=et4_nested_fixture;
 struct inode inode={.i_sb=&f->super};struct file file={.inode=&inode,.private_data=f->cleanup_description};
 et4_query_again=false;et4_nested_ran=true;
 et4_nested_err=hfs_release(&inode,&file);
 if(!et4_nested_err){assert(!file.private_data);f->cleanup_description=NULL;}
}

/* T4 (ManyAtOnce): every prepaid object of one mount released at once, on
 * a full window. Within a chain of ET4_MANY_CHAIN, each cleanup starts in
 * the previous one's QUERY poll, so the chain is in flight together (units
 * moved into requests) before its innermost completes. The chains run back
 * to back with no retirement between them, so nr_requests climbs to the
 * job count. A single chain of all 47 does not work in this single-threaded
 * model: the outermost QUERY's 30 s exchange deadline runs out while the
 * inner ones run (each a full round trip to the host), and that claim turns
 * uncertain. */
#define ET4_MANY_CHAIN 4U
enum { ET4_MANY_FORGET, ET4_MANY_HELD, ET4_MANY_RELEASE, ET4_MANY_EXIT };
static struct {
 struct fixture_session *f;unsigned next,total,depth,peak_depth,failed;u32 peak_sum,peak_requests;
 int kind[128];unsigned index[128];int err[128];unsigned long ms[128];
} et4_many;
static void et4_many_run(unsigned i);
static void et4_many_hook(void) {
 if(et4_many.next<et4_many.total&&et4_many.next%ET4_MANY_CHAIN)et4_many_run(et4_many.next++);
}
static void et4_many_run(unsigned i) {
 struct fixture_session *f=et4_many.f;struct hfs_session *s=f->session;unsigned index=f-fixtures,n=et4_many.index[i];int err=0;
 unsigned long start=jiffies;
 et4_sleep_hook=et4_many_hook;
 if(++et4_many.depth>et4_many.peak_depth)et4_many.peak_depth=et4_many.depth;
 if(et4_many.kind[i]==ET4_MANY_FORGET){
  struct hfs_forget *forget=et4_tokens[index][n];et4_tokens[index][n]=NULL;
  hfs_forget_work(&forget->work);err=s->blocked?-EHOSTDOWN:0;
 }else if(et4_many.kind[i]==ET4_MANY_HELD){
  struct hfs_forget *forget=f->tokens[n];f->tokens[n]=NULL;
  hfs_forget_work(&forget->work);err=s->blocked?-EHOSTDOWN:0;
 }else if(et4_many.kind[i]==ET4_MANY_RELEASE){
  err=slot_close(f,n);
 }else{
  struct hfs_process *process=hfs_process_find(s,&f->pid);assert(process&&process->exit_unit);
  hfs_process_exit_work(&process->exit_work);err=s->blocked?-EHOSTDOWN:0;
 }
 mutex_lock(&s->lock);
 u32 sum=s->nr_requests+s->window_units;
 if(sum>et4_many.peak_sum)et4_many.peak_sum=sum;
 if(s->nr_requests>et4_many.peak_requests)et4_many.peak_requests=s->nr_requests;
 assert(sum<=HFS_CLAIM_WINDOW);
 mutex_unlock(&s->lock);
 et4_many.err[i]=err;et4_many.ms[i]=jiffies-start;if(err)et4_many.failed++;
 et4_many.depth--;
}
static void et4_many_at_once(struct fixture_session *f,unsigned id) {
 struct hfs_session *s=f->session;unsigned index=f-fixtures,n=0;
 memset(&et4_many,0,sizeof(et4_many));et4_many.f=f;
 /* Interleave the kinds: tokens of both sorts, descriptions, the process. */
 for(unsigned round=0;round<64;round++){
  if(round<ARRAY_SIZE(et4_tokens[0])&&et4_tokens[index][round]){et4_many.kind[n]=ET4_MANY_FORGET;et4_many.index[n++]=round;}
  if(round<ARRAY_SIZE(f->tokens)&&f->tokens[round]){
   if(f->dentries[round]){hfs_cap_free(f->dentries[round]);f->dentries[round]=NULL;}
   et4_many.kind[n]=ET4_MANY_HELD;et4_many.index[n++]=round;
  }
  if(round<ARRAY_SIZE(f->opens)&&f->opens[round]){et4_many.kind[n]=ET4_MANY_RELEASE;et4_many.index[n++]=round;}
  if(round==3){et4_many.kind[n]=ET4_MANY_EXIT;et4_many.index[n++]=0;}
  assert(n<ARRAY_SIZE(et4_many.kind)-3);
 }
 et4_many.total=n;et4_many.next=0;
 u32 units=s->window_units;
 et4_query_again=true;
 while(et4_many.next<et4_many.total)et4_many_run(et4_many.next++);
 et4_query_again=false;et4_sleep_hook=NULL;
 assert(et4_many.next==et4_many.total);
 char reply[512];unsigned long longest=0;
 for(unsigned i=0;i<n;i++)if(et4_many.ms[i]>longest)longest=et4_many.ms[i];
 int length=snprintf(reply,sizeof(reply),"{\"jobs\":%u,\"units\":%u,\"failed\":%u,\"peak_depth\":%u,\"peak_sum\":%u,\"peak_requests\":%u,\"longest_ms\":%lu,\"blocked\":%s}",
  n,units,et4_many.failed,et4_many.peak_depth,et4_many.peak_sum,et4_many.peak_requests,longest,s->blocked?"true":"false");
 done(id,0,reply,length);
}

/* Interleaving (9.2, "two grants racing for the last window slots"): grant
 * A takes the window's last two slots (its unit and its LOOKUP); grant B,
 * run in A's QUERY poll, finds no room, retires its own session once
 * (nothing is retirable: A is in flight) and fails ENOSPC with nothing
 * charged or numbered. */
static const char *et4_race_lookup;static unsigned et4_race_token;
static void et4_nested_grant(void) {
 struct fixture_session *f=et4_nested_fixture;struct hfs_session *s=f->session;
 u64 claim=s->next_claim;struct et4_lane before=et4_lane();u32 units=s->window_units;
 et4_query_again=false;et4_nested_ran=true;
 et4_nested_err=et4_grant_token(f,et4_race_token+1,et4_race_lookup);
 assert(s->next_claim==claim&&s->window_units==units&&et4_lane_equal(before,et4_lane()));
}

/* Interleaving (9.2, "a pressure round on mount A while B's cleanup runs,
 * and while B's grant charges a unit"): mount A's hfs_retire_shared round
 * (it also offers B's retirable requests) runs inside B's FORGET QUERY poll,
 * then inside B's unit allocation of a new grant. B's cleanup and grant
 * both succeed, with the unit accounting exact. Each round records its
 * return and how many of B's requests it retired (et4_pressure_err/freed,
 * round 0 in the FORGET, round 1 in the grant). B has a retirable request
 * at each (the host test's unretired grant LOOKUP, then the finished
 * FORGET), so each round must retire one of B's. */
static struct fixture_session *et4_pressure_other,*et4_pressure_self;
static int et4_pressure_err[2];
static unsigned et4_pressure_freed[2],et4_pressure_round;
static void et4_nested_pressure(void) {
 struct hfs_session *b=et4_pressure_self->session;u32 before=b->nr_requests;
 et4_query_again=false;et4_nested_ran=true;
 et4_pressure_err[et4_pressure_round]=hfs_retire_shared(et4_pressure_other->session,false,hfs_retire_generation());
 et4_pressure_freed[et4_pressure_round]=before-b->nr_requests;
}
static void et4_pressure_unit_hook(size_t length) {
 if(length!=sizeof(struct hfs_cleanup_unit))return;
 et4_allocation_hook=NULL;et4_nested_pressure();
}

/* T7's reply rewrite (consumer.c's FETCH path): pad the QUERY body, or give
 * a TERMINAL result a non-empty data field with its id recomputed as
 * hfs_result_validate does, then re-frame it with the body's new hash. */
static bool et4_rewrite(unsigned index,u64 cell,void *reply,u32 *reply_len,u32 capacity) {
 static char next[HFS_CHUNK_MAX];
 u8 *frame=(u8 *)reply+1;u16 kind=frame[12]|frame[13]<<8;
 const void *body=NULL;u32 total=0,body_len=0,next_len;u8 hash[32];
 const uuid_t *session=&(*fixtures[index].session).enrollment.session;
 assert(!hfs_frame_decode_version(4,frame,*reply_len-1,kind,session,cell,0,&total,hash,&body,&body_len)&&total==body_len);
 memcpy(next,body,body_len);next_len=body_len;
 if(!strcmp(et4_rewrite_mode,"pad")){
  assert(et4_rewrite_size>=body_len&&et4_rewrite_size<=sizeof(next));
  memset(next+body_len,' ',et4_rewrite_size-body_len);next_len=et4_rewrite_size;
 }else{
  static const char *const fields[]={"attributes","capabilities","capacity","code","count","data","entries","publication"};
  struct hfs_json *json=NULL;assert(!hfs_json_parse(body,body_len,&json));
  int payload=hfs_json_field(json,0,"payload"),status=hfs_json_field(json,payload,"status");
  if(!hfs_json_is(json,status,"\"TERMINAL\"")){hfs_json_free(json);return false;}
  int result=hfs_json_field(json,payload,"result");
  u32 start=json->tokens[result].start,end=json->tokens[result].end;hfs_json_free(json);
  char *data=memmem(next+start,end-start,"\"data\":\"\"",9);assert(data);
  memmove(data+10,data+8,next_len-(data+8-next));memcpy(data+8,"00",2);next_len+=2;end+=2;
  assert(!hfs_json_parse(next,next_len,&json));
  payload=hfs_json_field(json,0,"payload");result=hfs_json_field(json,payload,"result");
  struct hfs_buf original;assert(!hfs_buf_init(&original,HFS_BODY_MAX));
  hfs_buf_literal(&original,"{");
  for(unsigned i=0;i<ARRAY_SIZE(fields);i++){
   hfs_buf_printf(&original,"%s\"%s\":",i?",":"",fields[i]);
   hfs_buf_token(&original,json,hfs_json_field(json,result,fields[i]));
  }
  hfs_buf_literal(&original,"}");assert(!original.error);
  u8 id[32];hfs_hash(original.data,original.len,id);hfs_buf_free(&original);hfs_json_free(json);
  char *at=memmem(next+start,end-start,"\"id\":\"",6);assert(at);
  for(unsigned i=0;i<32;i++){static const char digits[]="0123456789abcdef";at[6+2*i]=digits[id[i]>>4];at[7+2*i]=digits[id[i]&15];}
 }
 assert(!hfs_frame_encode_version(4,kind,session,cell,next,next_len,0,frame,&capacity));
 *reply_len=capacity+1;
 et4_rewrite_mode[0]=0;et4_rewrites++;
 return true;
}
/* T7: allocations of exactly the padded size while the cleanup runs. */
static unsigned et4_sized_allocations;
static void et4_size_hook(size_t length) { if(length==et4_rewrite_size)et4_sized_allocations++; }

/* T6: allocation sizes and pool use while hfs_retire resolves a cleanup
 * gap. */
static struct hfs_session *et4_gap_session;
static unsigned et4_gap_small,et4_gap_large;static u32 et4_gap_pool_slots;static u64 et4_gap_pool_used;
static void et4_gap_hook(size_t length) {
 struct hfs_completion *pool=et4_gap_session->cleanup_overflow;
 if(length==HFS_CLEANUP_PAYLOAD_MAX)et4_gap_small++;
 if(length==HFS_BODY_MAX)et4_gap_large++;
 if(pool->nr_slots>et4_gap_pool_slots)et4_gap_pool_slots=pool->nr_slots;
 if(pool->used>et4_gap_pool_used)et4_gap_pool_used=pool->used;
}

static bool et4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 struct hfs_session *s=f->session;unsigned index=f-fixtures;int err=0;
 if(!strcmp(operation,"UNIT_STATS")){
  char state[320];struct et4_lane lane=et4_lane();struct hfs_completion *pool=s->cleanup_overflow;
  mutex_lock(&s->lock);
  int length=snprintf(state,sizeof(state),"{\"window_units\":%u,\"requests\":%u,\"slots\":%u,\"received\":%u,\"bytes\":%llu,\"pool_slots\":%u,\"pool_received\":%u,\"pool_used\":%llu,\"blocked\":%s}",
   s->window_units,s->nr_requests,lane.slots,lane.received,(unsigned long long)lane.bytes,pool?pool->nr_slots:0,pool?pool->nr_received:0,(unsigned long long)(pool?pool->used:0),s->blocked?"true":"false");
  assert(s->nr_requests+s->window_units<=HFS_CLAIM_WINDOW);
  mutex_unlock(&s->lock);
  done(id,0,state,length);return true;
 }
 if(!strcmp(operation,"UNIT_CHARGE")){
  char charge[128];struct et4_lane c=et4_unit_roundtrip(s);
  int length=snprintf(charge,sizeof(charge),"{\"slots\":%u,\"received\":%u,\"bytes\":%llu}",c.slots,c.received,(unsigned long long)c.bytes);
  done(id,0,charge,length);return true;
 }
 if(!strcmp(operation,"LANE_FILL")){et4_fill(s,tail);done(id,0,NULL,0);return true;}
 if(!strcmp(operation,"LANE_UNFILL")){et4_unfill(s);done(id,0,NULL,0);return true;}
 if(!strcmp(operation,"GRANT_TOKEN")){
  unsigned n;int used=0;assert(sscanf(tail,"%u %n",&n,&used)==1);
  done(id,et4_grant_token(f,n,tail+used),NULL,0);return true;
 }
 if(!strcmp(operation,"RELEASE_TOKEN")){
  /* The actual FORGET worker on a held token; on success the record and
   * its used unit's request are the session's, on failure the record
   * (with the unit, if not numbered) stays listed. */
  unsigned n=(unsigned)strtoul(tail,NULL,10);struct hfs_forget *forget;
  assert(index<2&&n<ARRAY_SIZE(et4_tokens[0]));forget=et4_tokens[index][n];
  if(!forget){done(id,-ENOENT,NULL,0);return true;}
  u32 units=s->window_units,requests=s->nr_requests;bool prepaid=forget->unit;struct et4_lane before=et4_lane();
  hfs_forget_work(&forget->work);
  err=s->blocked?-EHOSTDOWN:0;
  if(!err){
   struct et4_lane after=et4_lane();
   et4_tokens[index][n]=NULL;
   /* G4: a prepaid FORGET charges nothing (freeing the record's grant copy
    * may only return lane capacity); its unit became the request. */
   if(prepaid){
    assert(after.slots<=before.slots&&after.received<=before.received&&after.bytes<=before.bytes);
    assert(s->window_units==units-1&&s->nr_requests==requests+1);
   }
  }
  et4_window_check(s);
  done(id,err,NULL,0);return true;
 }
 if(!strcmp(operation,"STALL")){
  /* An unadopted ROOT result at the head of the unretired prefix: every
   * hfs_retire stops at it and frees nothing, as a BLOCKED retirement
   * does (4.5: "stuck behind an unretirable prefix"). */
  struct hfs_buf args={0};assert(index<2&&!et4_stall[index]&&!hfs_args_init(&args));
  hfs_buf_literal(&args,"{}");
  err=hfs_call(s,"ROOT",&args,&f->credential,false,&et4_stall[index]);hfs_buf_free(&args);
  et4_window_check(s);
  done(id,err,NULL,0);return true;
 }
 if(!strcmp(operation,"UNSTALL")){
  assert(index<2&&et4_stall[index]);hfs_result_adopt(s,et4_stall[index]);hfs_json_free(et4_stall[index]);et4_stall[index]=NULL;
  done(id,0,NULL,0);return true;
 }
 if(!strcmp(operation,"WINDOW_GETATTR")){
  /* One ordinary call through the actual hfs_call; its result is held so the
   * request stays unretired (users) until RETIRE drops it. */
  struct hfs_buf args={0};struct hfs_json *result=NULL;assert(!hfs_args_init(&args));args.len=decode_hex(tail,args.data,args.cap);
  u64 claim=s->next_claim,cell=s->next_cell;
  err=hfs_call(s,"GETATTR",&args,&f->credential,false,&result);hfs_buf_free(&args);
  if(err==-ENOSPC)assert(s->next_claim==claim&&s->next_cell<=cell+1); /* the own-session RETIRE may take a cell */
  if(!err){assert(f->nr_held_results<ARRAY_SIZE(f->held_results));f->held_results[f->nr_held_results++]=result;}
  et4_window_check(s);
  done(id,err,NULL,0);return true;
 }
 if(!strcmp(operation,"CALLERS_PREPAID")){
  /* T1 (M1, M4, M5, M9, M22): with the ordinary lane full of one kind for
   * each caller (slots, Received, bytes, then all three), every production
   * cleanup caller runs on its prepaid unit: success, no block, no fresh
   * lane charge, the unit moved into the request (window_units - 1,
   * nr_requests + 1), and the overflow pool untouched. T8 (M19): the
   * description's second close finds no unit and the lane full: -ENOSPC,
   * nothing numbered, no block and no WARN. */
  static const char *kinds[]={"slots","received","bytes","all"};
  struct inode inode={.i_sb=&f->super};struct file file={.inode=&inode,.private_data=f->cleanup_description};
  fixture_set_current(f);
  assert(f->cleanup_description&&f->cleanup_forget&&f->cleanup_forget->unit);
  for(unsigned op=0;op<4;op++){
   /* x84 end to end, as CLEANUP_CALLER: each caller first meets another
    * request's pending ALLOCATE (an earmark for the worker opcodes) and
    * waits for it to clear; the unit stays put meanwhile. */
   struct hfs_request x84_owner={.session=s,.earmarked=op>=2};struct x84_clearer x84;
   et4_fill(s,kinds[op]);
   struct et4_lane before=et4_lane();u32 units=s->window_units,requests=s->nr_requests;
   x84_clear_start(&x84,s,&x84_owner,30,false);
   if(op==0){
    err=hfs_flush(&file,NULL);
    assert(!err&&!f->cleanup_description->close_unit);
    u64 claim=s->next_claim,cell=s->next_cell;u32 after_units=s->window_units,after_requests=s->nr_requests;
    assert(hfs_flush(&file,NULL)==-ENOSPC&&s->next_claim==claim&&!s->blocked);
    assert(s->window_units==after_units&&s->nr_requests<=after_requests&&s->next_cell>=cell);
   }else if(op==1){
    err=hfs_release(&inode,&file);
    if(!err){assert(!file.private_data);f->cleanup_description=NULL;}
   }else if(op==2){
    hfs_forget_work(&f->cleanup_forget->work);err=s->blocked?-EHOSTDOWN:0;
    if(!err)f->cleanup_forget=NULL;
   }else{
    struct hfs_process *process=hfs_process_find(s,&f->pid);assert(process&&process->exit_unit);
    hfs_process_exit_work(&process->exit_work);err=s->blocked?-EHOSTDOWN:0;
    /* ct4: the request took the unit; the answered exit released the record
     * (or left it, answered, to the family reap): not dereferenced here. */
    if(!err)assert(ct4_exit_answered(s,&f->pid));
   }
   assert(atomic_load(&x84.cleared));x84_clear_join(&x84);
   assert(!err&&!s->blocked);
   /* No fresh charge: the lane never grows. It may shrink: a successful
    * release discards the description, returning its own record. */
   struct et4_lane after=et4_lane();
   if(after.slots>before.slots||after.received>before.received||after.bytes>before.bytes||s->window_units!=units-1||s->nr_requests!=requests+1)
    fprintf(stderr,"et4 CALLERS_PREPAID op %u (%s): lane %u/%u/%llu -> %u/%u/%llu, units %u -> %u, requests %u -> %u\n",op,kinds[op],
     before.slots,before.received,(unsigned long long)before.bytes,after.slots,after.received,(unsigned long long)after.bytes,units,s->window_units,requests,s->nr_requests);
   assert(after.slots<=before.slots&&after.received<=before.received&&after.bytes<=before.bytes);
   assert(s->window_units==units-1&&s->nr_requests==requests+1);
   assert(!s->cleanup_overflow->nr_slots);
   et4_window_check(s);
   et4_unfill(s);
  }
  done(id,0,NULL,0);return true;
 }
 if(!strcmp(operation,"INODE_SITES")){et4_inode_sites(f,tail);done(id,0,NULL,0);return true;}
 if(!strcmp(operation,"REPLY_CAP")){
  /* T7 (M11): REPLY_CAP pad <n> | data. The cleanup FORGET's QUERY reply
   * is rewritten; the reply is the FORGET's code, whether the session
   * blocked, and how often a buffer of exactly n bytes was allocated. */
  char mode[8];unsigned size=0;assert(sscanf(tail,"%7s %u",mode,&size)>=1);
  assert(f->cleanup_forget&&f->cleanup_forget->unit&&!et4_rewrite_mode[0]);
  strcpy(et4_rewrite_mode,mode);et4_rewrite_size=size;et4_rewrites=0;et4_sized_allocations=0;
  et4_allocation_hook=et4_size_hook;
  hfs_forget_work(&f->cleanup_forget->work);err=s->blocked?-EHOSTDOWN:0;
  et4_allocation_hook=NULL;
  if(!err)f->cleanup_forget=NULL;
  char reply[160];int length=snprintf(reply,sizeof(reply),"{\"err\":%d,\"blocked\":%s,\"rewrites\":%u,\"allocations\":%u,\"armed\":%s}",
   err,s->blocked?"true":"false",et4_rewrites,et4_sized_allocations,et4_rewrite_mode[0]?"true":"false");
  et4_rewrite_mode[0]=0;
  done(id,0,reply,length);return true;
 }
 if(!strcmp(operation,"GAP_WATCH")){
  /* T6 (M18): one hfs_retire round, as RETIRE, while counting the gap
   * scratch allocations (HFS_CLEANUP_PAYLOAD_MAX against HFS_BODY_MAX) and
   * the overflow pool's peak use. */
  hfs_json_free(f->ordinary_result);f->ordinary_result=NULL;
  while(f->nr_held_results)hfs_json_free(f->held_results[--f->nr_held_results]);
  et4_gap_session=s;et4_gap_small=et4_gap_large=0;et4_gap_pool_slots=0;et4_gap_pool_used=0;
  et4_allocation_hook=et4_gap_hook;err=hfs_retire(s);et4_allocation_hook=NULL;
  char reply[200];int length=snprintf(reply,sizeof(reply),"{\"err\":%d,\"small\":%u,\"large\":%u,\"pool_peak_slots\":%u,\"pool_peak_used\":%llu,\"pool_idle\":%s}",
   err,et4_gap_small,et4_gap_large,et4_gap_pool_slots,(unsigned long long)et4_gap_pool_used,hfs_completion_idle(s->cleanup_overflow)&&!s->cleanup_overflow->closed?"true":"false");
  done(id,0,reply,length);return true;
 }
 if(!strcmp(operation,"FLUSH_RACE")||!strcmp(operation,"EXIT_RACE")){
  /* Interleaving (9.2, "flush vs flush on the close unit"): a second
   * hfs_flush of the same description (a dup'd fd) runs in the first's
   * QUERY poll. The first took the CLOSE unit when it numbered its
   * request; the second finds none and takes the non-prepaid path (a fresh
   * cleanup-profile charge; the lane has room here). Exactly one unit
   * moved, and the overflow pool is untouched and open (M12).
   * T9 (ExitRace): the process's PROCESS_EXIT work and the description's
   * final RELEASE run at once (the release in the exit's QUERY poll), both
   * prepaid, both succeed without a block; the release's discard returns
   * the unused CLOSE unit (P7). */
  bool flush=!strcmp(operation,"FLUSH_RACE");
  struct inode inode={.i_sb=&f->super};struct file file={.inode=&inode,.private_data=f->cleanup_description};
  struct hfs_process *process=hfs_process_find(s,&f->pid);
  assert(f->cleanup_description&&f->cleanup_description->release_unit);
  assert(flush?f->cleanup_description->close_unit!=NULL:(process&&process->exit_unit));
  u32 returned=f->cleanup_description->close_unit?1:0;
  fixture_set_current(f);
  u32 units=s->window_units,requests=s->nr_requests;struct hfs_completion *pool=s->cleanup_overflow;
  et4_nested_fixture=f;et4_nested_file=&file;et4_nested_err=1;et4_nested_ran=false;
  et4_query_again=true;et4_sleep_hook=flush?et4_nested_flush:et4_nested_release;
  if(flush)err=hfs_flush(&file,NULL);
  else{hfs_process_exit_work(&process->exit_work);err=s->blocked?-EHOSTDOWN:0;}
  et4_query_again=false;et4_sleep_hook=NULL;
  assert(et4_nested_ran&&!err&&!et4_nested_err&&!s->blocked);
  if(flush)assert(!f->cleanup_description->close_unit&&f->cleanup_description->release_unit&&s->window_units==units-1);
  /* ct4: the record is released with its answered PROCESS_EXIT (its unit
   * went into the request), so it is looked up again, not dereferenced. */
  else assert(ct4_exit_answered(s,&f->pid)&&!f->cleanup_description&&s->window_units==units-2-returned);
  assert(s->nr_requests==requests+2);
  et4_settle(s);
  assert(hfs_completion_idle(pool)&&!pool->closed&&s->cleanup_overflow==pool);
  et4_window_check(s);
  done(id,0,NULL,0);return true;
 }
 if(!strcmp(operation,"MANY_AT_ONCE")){et4_many_at_once(f,id);return true;}
 if(!strcmp(operation,"WINDOW_RACE")){
  /* WINDOW_RACE n <LOOKUP args>: see et4_nested_grant. Units are held until
   * the window has exactly two slots left; A is et4_tokens[n], B would be
   * n + 1. Returns B's code. */
  unsigned n;int used=0;assert(sscanf(tail,"%u %n",&n,&used)==1);
  struct hfs_cleanup_unit *held[HFS_CLAIM_WINDOW];unsigned nr=0;u32 room;
  et4_settle(s);
  for(;;){
   mutex_lock(&s->lock);room=HFS_CLAIM_WINDOW-s->nr_requests-s->window_units;mutex_unlock(&s->lock);
   if(room<=2)break;
   assert(nr<ARRAY_SIZE(held)&&!hfs_cleanup_reserve_new(s,1,&held[nr])&&held[nr]);nr++;
  }
  assert(room==2);
  et4_nested_fixture=f;et4_race_lookup=tail+used;et4_race_token=n;et4_nested_err=1;et4_nested_ran=false;
  et4_query_again=true;et4_sleep_hook=et4_nested_grant;
  err=et4_grant_token(f,n,tail+used);
  et4_query_again=false;et4_sleep_hook=NULL;
  assert(!err&&et4_nested_ran&&et4_nested_err==-ENOSPC&&!s->blocked);
  while(nr)hfs_cleanup_reserve_put(held[--nr]);
  et4_window_check(s);
  done(id,0,NULL,0);return true;
 }
 if(!strcmp(operation,"WINDOW_BUSY")){
  /* Interleaving (9.2, "the window's hfs_retire vs a pressure round on the
   * same session"): with the window full of units, an ordinary GETATTR's
   * window retry (hfs_call's own hfs_retire) meets a concurrent retirement
   * round on the same session (BUSY_RETIRE's thread holds the retirement
   * mutex first). The two serialize on the mutex; the call then finds the
   * window still full and fails ENOSPC with no claim. */
  struct hfs_cleanup_unit *held[HFS_CLAIM_WINDOW];unsigned nr=0;u32 room;
  struct hfs_buf args={0};struct hfs_json *result=NULL;
  et4_settle(s);
  for(;;){
   mutex_lock(&s->lock);room=HFS_CLAIM_WINDOW-s->nr_requests-s->window_units;mutex_unlock(&s->lock);
   if(room<2)break;
   assert(nr<ARRAY_SIZE(held)&&!hfs_cleanup_reserve_new(s,1,&held[nr])&&held[nr]);nr++;
  }
  if(room==1){
   /* A unit needs two slots; fill the last one with a unit's slot taken
    * by hand, so the window is exactly full. */
   mutex_lock(&s->lock);s->window_units++;mutex_unlock(&s->lock);
  }
  assert(!hfs_args_init(&args));args.len=decode_hex(tail,args.data,args.cap);
  u64 claim=s->next_claim;
  busy_retire_session=s;atomic_store(&busy_retire_state,1);
  err=hfs_call(s,"GETATTR",&args,&f->credential,false,&result);hfs_buf_free(&args);
  assert(atomic_load(&busy_retire_state)==3);assert(!pthread_join(busy_retire_thread,NULL));
  atomic_store(&busy_retire_state,0);busy_retire_session=NULL;
  assert(err==-ENOSPC&&!result&&s->next_claim==claim&&!s->blocked);
  if(room==1){mutex_lock(&s->lock);s->window_units--;mutex_unlock(&s->lock);}
  while(nr)hfs_cleanup_reserve_put(held[--nr]);
  et4_window_check(s);
  done(id,0,NULL,0);return true;
 }
 if(!strcmp(operation,"PRESSURE_RACE")){
  /* PRESSURE_RACE n <LOOKUP args>: see et4_nested_pressure; f is mount B,
   * the other fixture mount A. B's FORGET is et4_tokens[n]; its new grant
   * is et4_tokens[n + 1]. */
  unsigned n;int used=0;assert(sscanf(tail,"%u %n",&n,&used)==1&&index<2);
  struct hfs_forget *forget=et4_tokens[index][n];assert(forget&&forget->unit);
  et4_pressure_other=&fixtures[1-index];et4_pressure_self=f;
  u32 units=s->window_units,requests=s->nr_requests;
  et4_nested_ran=false;et4_pressure_round=0;et4_pressure_err[0]=et4_pressure_err[1]=1;
  et4_pressure_freed[0]=et4_pressure_freed[1]=0;
  /* Listed in hfs_sessions as mounted sessions are (share_sessions, 6m4),
   * so A's round offers B's retirable requests. */
  share_sessions(true);
  et4_query_again=true;et4_sleep_hook=et4_nested_pressure;
  hfs_forget_work(&forget->work);
  et4_query_again=false;et4_sleep_hook=NULL;
  assert(et4_nested_ran&&!s->blocked&&s->window_units==units-1&&s->nr_requests<=requests+1);
  et4_tokens[index][n]=NULL;
  /* The same round inside the new grant's unit allocation. */
  et4_nested_ran=false;units=s->window_units;et4_pressure_round=1;
  et4_allocation_hook=et4_pressure_unit_hook;
  err=et4_grant_token(f,n+1,tail+used);
  et4_allocation_hook=NULL;
  share_sessions(false);
  assert(!err&&et4_nested_ran&&!s->blocked&&s->window_units==units+1&&et4_tokens[index][n+1]->unit);
  char reply[96];int length=snprintf(reply,sizeof(reply),"{\"pressure\":[%d,%d],\"freed\":[%u,%u]}",
   et4_pressure_err[0],et4_pressure_err[1],et4_pressure_freed[0],et4_pressure_freed[1]);
  done(id,0,reply,length);return true;
 }
 if(!strcmp(operation,"PROCESS_ADD")){
  /* T11: n more live processes (each first capture charges its PROCESS_EXIT
   * unit). Stops at the first refusal, which must be clean: nothing
   * charged, no block. Replies the count added and the refusal's code. */
  static struct pid pids[64];static unsigned nr_pids;
  unsigned want=(unsigned)strtoul(tail,NULL,10),added=0;struct pid *saved=primitive_current_task.pid;
  while(added<want){
   assert(nr_pids<ARRAY_SIZE(pids));
   struct pid *pid=&pids[nr_pids];pid->number=3000+nr_pids;pid->refs=1;
   struct et4_lane before=et4_lane();u32 units=s->window_units;struct hfs_cred *cred=NULL;
   primitive_current_task.pid=pid;
   err=hfs_capture(s,&init_user_ns,&cred);
   primitive_current_task.pid=saved;
   if(err){assert(!cred&&et4_lane_equal(before,et4_lane())&&s->window_units==units&&!s->blocked);break;}
   hfs_cred_free(cred);nr_pids++;added++;
  }
  char reply[64];int length=snprintf(reply,sizeof(reply),"{\"added\":%u,\"err\":%d}",added,err);
  done(id,0,reply,length);return true;
 }
 return false;
}
