// SPDX-License-Identifier: GPL-2.0-only
/* Actual pressure/mkwrite/stop/install C. PTE, VFS cache, source verification and
 * transport result primitives are fixtures, never running-kernel proof.
 */
unsigned int hfs_test_alloc_call,hfs_test_alloc_fail;
size_t hfs_test_last_allocation_size;
#include "production.c"
static struct folio folios[128];
static struct hfs_lease leases[128];
static struct hfs_view_ticket release_credits[128];
static uuid_t generation={{1}},recall={{2}};
static int releases,invalid_source,mapping_error;
static struct hfs_lease *last_release;
static struct hfs_json *target_event;
static struct vm_area_struct *test_vma;
static int reserve(void *s,u64 bytes,bool control,void **out)
{
 (void)control;assert(s==test_session && bytes);*out=malloc(1);assert(*out);atomic_fetch_add(&reservations,1);return 0;
}
static void unreserve(void *s,void *credit)
{ assert(s==test_session && credit);free(credit);atomic_fetch_sub(&reservations,1); }
static void unmap_mapping_range(struct address_space *mapping,int start,int length,int cows)
{
 assert(mapping && !start && !length && !cows && observed_view->phase==HFS_VIEW_RECALLING && !observed_view->active);
 for(unsigned int i=0;i<ARRAY_SIZE(folios);i++)if(folios[i].mapping==mapping)folios[i].page.mapped=false;
 atomic_fetch_add(&unmaps,1);
}
static int invalidate_inode_pages2(struct address_space *mapping)
{
 for(unsigned int i=0;i<ARRAY_SIZE(folios);i++) {
  struct folio *f=&folios[i];if(f->mapping!=mapping || !f->page.private)continue;
  assert(!f->page.locked);lock_page(&f->page);
  if(f->page.dirty) {int err=hfs_cache_aops.launder_folio(f);if(err){unlock_page(&f->page);return err;}}
  hfs_cache_aops.invalidate_folio(f,0,PAGE_SIZE);f->mapping=NULL;
  hfs_cache_aops.free_folio(f);unlock_page(&f->page);
 }
 return 0;
}
static struct hfs_json *other_target_event; // 1h4: a recall that moves the target
/* xf4: the advance candidate's lease ({"target":{"t":3}}, hash 3) and the
 * same cut as a recall's event (advance_event). A lease reply is current
 * only as hfs_received_selected models it: the view holds that target at the
 * revision the receipt captured (advance_capture, below).
 */
static struct hfs_json *advance_json,*advance_event;
static u64 advance_capture;
int hfs_view_target(struct hfs_session *session,const struct hfs_json *event,int token,uuid_t *visibility,u8 hash[32])
{
 assert(session==test_session && (event==target_event || event==other_target_event || event==advance_json || event==advance_event) && token==hfs_json_field(event,0,"target"));
 if(invalid_source)return -EACCES;
 if(event==advance_json && (session->view->target_hash[0]!=3 || session->view->revision!=advance_capture))return -ESTALE;
 *visibility=generation;memset(hash,0,32);hash[0]=event==advance_json || event==advance_event ? 3 : event==other_target_event;return 0;
}
/* xf4: hfs_view_advance_supported (hfs_lease.c, not part of this build) is
 * advance_supported; hfs_view_advance_target is a model of the native check
 * (hfs_received_advance): refused (advance_verify_err, or -ESTALE) unless
 * the LIVE view still holds expected at the revision its receipt captured
 * (advance_capture: the view's revision when the host model answered).
 */
static bool advance_supported;
static int advance_verify_err;
static unsigned int advance_verifies;
bool hfs_view_advance_supported(const struct hfs_session *session)
{ assert(session==test_session);return advance_supported; }
int hfs_view_advance_target(struct hfs_session *session,const struct hfs_json *json,int token,
                            const struct hfs_buf *expected,uuid_t *visibility,u8 hash[32])
{
 struct hfs_view *view=session->view;
 assert(session==test_session && json && token==hfs_json_field(json,0,"target"));
 advance_verifies++;
 if(advance_verify_err)return advance_verify_err;
 if(view->phase!=HFS_VIEW_LIVE || view->revision!=advance_capture || view->target.len!=expected->len ||
    memcmp(view->target.data,expected->data,expected->len))return -ESTALE;
 *visibility=generation;memset(hash,0,32);hash[0]=3;return 0;
}
/* 1a4: hfs_mmap_fail's once-per-session line names the session, the worker
 * step, the host event and ACK phases, the host's reply status, the view
 * phase and the recall. zq3-r11's case: DRAINED for an INSTALL_DRAIN event,
 * answered STALE (-116). The event executor's record is filled by the actual
 * hfs_mmap_note_event and hfs_mmap_word, as hfs_mmap_events and hfs_mmap_ack
 * do; the ACK exchange itself is not run here.
 */
static void view_worker_log_checks(struct hfs_session *session)
{
 static const char event[]="{\"payload\":{\"event\":{\"phase\":\"INSTALL_DRAIN\"}}}";
 static const char stale[]="{\"payload\":{\"status\":\"STALE\"}}";
 static const char hostile[]="{\"payload\":{\"status\":\"OK fake%n\"}}";
 struct hfs_mmap_control control={.view=session->view};
 struct hfs_json *json;int body;
 uuid_t recall_id={{0x12,0x34}};
 session->enrollment.session=(uuid_t){{0xab,0xcd,[15]=0xef}};
 session->block_reported=0;session->blocked=false;warnings=0;
 assert(!hfs_json_parse(event,strlen(event),&json));
 hfs_mmap_note_event(&control,json);hfs_json_free(json);
 assert(!strcmp(control.event_phase,"INSTALL_DRAIN") && !control.ack_phase && !control.ack_status[0]);
 control.ack_phase="DRAINED";
 assert(!hfs_json_parse(stale,strlen(stale),&json));body=hfs_json_field(json,0,"payload");
 hfs_mmap_word(json,hfs_json_field(json,body,"status"),control.ack_status,sizeof(control.ack_status));hfs_json_free(json);
 control.recall=recall_id;control.have_recall=true;
 hfs_mmap_fail_event(&control,-ESTALE,"DRAINED");
 assert(warnings==1 && control.error==-ESTALE && session->blocked && session->view->phase==HFS_VIEW_FENCED);
 assert(!strcmp(last_warning,"9p-hfs: session abcd0000-0000-0000-0000-0000000000ef view control worker stopped, error -116, exporter ERROR -, at DRAINED (event INSTALL_DRAIN, ack DRAINED, host status STALE, view phase INSTALLED_DRAIN, recall 12340000-0000-0000-0000-000000000000); later operations on this mount fail\n"));
 // Only its own bit: a later independent hfs_session_block still logs.
 assert(session->block_reported==2UL);
 // Once per session: another worker's stop logs nothing.
 hfs_mmap_fail(&control,-ETIMEDOUT,&(struct hfs_mmap_where){.step="VIEW_WAIT"});
 assert(warnings==1 && control.error==-ETIMEDOUT);
 // A session that already logged a block still logs its worker stop. A
 // VIEW_WAIT failure without a reply prints "-" for what it lacks, and host
 // text that is not a plain [A-Z_] word is never copied into the log.
 session->block_reported=1;
 char status[24]="";
 assert(!hfs_json_parse(hostile,strlen(hostile),&json));body=hfs_json_field(json,0,"payload");
 hfs_mmap_word(json,hfs_json_field(json,body,"status"),status,sizeof(status));
 assert(!strcmp(status,"?"));
 hfs_mmap_word(json,hfs_json_field(json,body,"missing"),status,sizeof(status));hfs_json_free(json);
 assert(!strcmp(status,"?"));
 status[0]=0;
 hfs_mmap_fail(&control,-ETIMEDOUT,&(struct hfs_mmap_where){.step="VIEW_WAIT",.status=status});
 assert(warnings==2 && session->block_reported==3UL);
 assert(!strcmp(last_warning,"9p-hfs: session abcd0000-0000-0000-0000-0000000000ef view control worker stopped, error -110, exporter ERROR -, at VIEW_WAIT (event -, ack -, host status -, view phase FENCED, recall -); later operations on this mount fail\n"));
 // oc4: the raw reason of the session's last exporter ERROR (UNAVAILABLE,
 // the host transport down, as in zq3-r12 R12-1) follows the errno.
 session->block_reported=1;session->exporter_error=5; // HFS_ERROR_UNAVAILABLE (hfs_policy.h, not included here)
 hfs_mmap_fail(&control,-EHOSTDOWN,&(struct hfs_mmap_where){.step="VIEW_WAIT"});
 assert(warnings==3 && session->block_reported==3UL);
 assert(!strcmp(last_warning,"9p-hfs: session abcd0000-0000-0000-0000-0000000000ef view control worker stopped, error -112, exporter ERROR 5, at VIEW_WAIT (event -, ack -, host status -, view phase FENCED, recall -); later operations on this mount fail\n"));
 session->exporter_error=0;
 // 1a4 review: a committed CREATE/MKDIR/SYMLINK whose initial attributes
 // timed out names the session and the opcode from the request's intent,
 // without blocking the session; a non-word opcode prints "?".
 struct hfs_request committed={0};
 static char mkdir_intent[]="{\"args\":{},\"opcode\":\"MKDIR\"}",odd_intent[]="{\"opcode\":\"mk\"}";
 session->blocked=false;
 committed.intent=(struct hfs_buf){.data=mkdir_intent,.len=sizeof(mkdir_intent)-1,.cap=sizeof(mkdir_intent)};
 hfs_attr_timeout_warn(session,&committed);
 assert(warnings==4 && !session->blocked);
 assert(!strcmp(last_warning,"9p-hfs: session abcd0000-0000-0000-0000-0000000000ef MKDIR committed but its initial attributes timed out behind a recall (-ETIMEDOUT); result retained unadopted, retirement floor pinned\n"));
 committed.intent=(struct hfs_buf){.data=odd_intent,.len=sizeof(odd_intent)-1,.cap=sizeof(odd_intent)};
 hfs_attr_timeout_warn(session,&committed);
 assert(warnings==5 && strstr(last_warning," ? committed "));
}
static void hfs_lease_get(struct hfs_lease *lease) { kref_get(&lease->refs); }
static void hfs_lease_free(struct hfs_lease *lease) { assert(atomic_fetch_sub(&lease->refs.refcount,1)>1); }
struct host_lease;
static struct host_lease *host_of(const struct hfs_lease *lease);
static void host_release(struct host_lease *lease);
static unsigned int sync_releases;
static int hfs_lease_release(struct hfs_session *session,struct hfs_lease *lease)
{
 struct hfs_view *view=session->view;u64 seq=view->sequence+1;int target=hfs_json_field(target_event,0,"target"),err;
 if(lease<leases || lease>=leases+ARRAY_SIZE(leases)){ // re4: a held observation lease
  assert(!lease->published && !lease->released);
  host_release(host_of(lease));lease->released=true;sync_releases++;return 0;
 }
 assert(lease->published && !lease->dirty && lease->release_ticket && lease->release_ticket->control);
 assert(!view->active && !pthread_mutex_trylock(&view->transitions.native));pthread_mutex_unlock(&view->transitions.native);
 assert(!pthread_mutex_trylock(&view->lock));pthread_mutex_unlock(&view->lock);
 for(unsigned int i=0;i<ARRAY_SIZE(folios);i++)assert(!folios[i].page.locked);
 releases++;last_release=lease;recall.b[0]++;
 err=hfs_view_stop(view,&generation,&recall,seq++);if(err)return err;
 err=hfs_view_seal(view);if(err)return err;
 err=hfs_mmap_install(view,target_event,target,&recall,seq++,false);if(err)return err;
 err=hfs_mmap_finish_drained(view);if(err)return err;
 err=hfs_mmap_install(view,target_event,target,&recall,seq++,true);if(err)return err;
 err=hfs_view_reopen(view,&recall,seq);if(err)return err;
 assert(lease->revoked);lease->released=true;return 0;
}
static void hfs_request_unhold(struct hfs_session *s,struct hfs_request *r) { (void)s;(void)r;abort(); }
/* gn4: hfs_lease_acquire_ex always puts its release ticket, which is NULL
 * once hfs_lease_own took it over; no test path puts an actual ticket.
 */
void hfs_view_ticket_put(struct hfs_view_ticket *ticket) { if (ticket) abort(); }
static int hfs_request_drain(struct hfs_session *s,struct hfs_request *r,struct hfs_json **out) { (void)s;(void)r;(void)out;abort(); }
static void hfs_dirty_mapping_error(struct hfs_view *v,struct hfs_dirty *d,int err) { (void)v;(void)d;mapping_error=err; }
static void clean_page(struct hfs_view *view,struct address_space *mapping,unsigned int index)
{
 struct hfs_view_stamp stamp;struct hfs_cache_page *entry;struct hfs_lease *lease=&leases[index];void *cookie;
 assert(!hfs_view_snapshot(view,&stamp));assert(!hfs_view_page_prepare(view,&stamp,&entry));
 memset(lease,0,sizeof(*lease));kref_init(&lease->refs);release_credits[index].control=true;
 lease->release_ticket=&release_credits[index];lease->description[0]=1;lease->visibility=generation;entry->lease=lease;
 folios[index]=(struct folio){.page={.locked=true,.uptodate=true,.refs=1},.mapping=mapping};
 assert(!hfs_view_page_attach(entry,&folios[index].page));
 assert(!hfs_view_page_enter(test_vma,&folios[index].page,false,&cookie));hfs_view_leave(cookie);
 folios[index].page.mapped=true;unlock_page(&folios[index].page);hfs_view_page_put(entry);
}
/* ie4 (zq3-r15 R15-1): hfs_mmap_begin's re-check after VIEW_ACQUIRE. The
 * acquisition and release are a model of the host controller
 * (internal/viewcontrol): a recall deactivates every lease of the domain
 * (quiesceParticipants) and advances its fence; a grant shares the active
 * lease of the same lineage (fence included, grantLease -> shareLease) or
 * makes a new one; a release of a shared lease only returns a holder
 * (releaseHolder), and any other release starts a recall while an active
 * lease of its lineage remains (releaseNeedsRecall), counted in
 * host_release_recalls. Such a recall runs while the next VIEW_ACQUIRE is
 * PENDING (pending_recall), as the release recall of R15-1 did. retry_hook
 * plays what else happens around one acquisition (a recall before or after
 * the grant, a fence, a session block, a recall that never ends); the first
 * stale_targets grants carry another target than the installed one. Queued
 * cleanup packets are recorded and released by run_cleanups, which plays
 * hfs_mmap_cleanup.
 */
/* 2f4: HOOK_PASSED is hfs_lease_acquire_ex's -EXDEV: a GRANTED that a later
 * recall passed before the view settled (hfs_view_grant_settle), handed out
 * with its lease for release.
 */
/* 1h4: HOOK_REINSTALL_BLOCKED is R19-1's shape: the acquisition was PENDING
 * while a recall reinstalled another target (the mount accepted its
 * REOPENED ACK), and re-admission answers BLOCKED for the old expectation.
 */
/* xf4: with host_advances an acquisition that requests advance is granted on
 * the host's current cut (advance_json), classified by the actual
 * hfs_lease_decode_target. HOOK_ADVANCE_REINSTALLED: a recall reinstalled
 * another target before the grant (a readmitted PENDING ticket: the receipt
 * gate refuses it, -EXDEV unadopted). HOOK_ADVANCE_SAME: it reinstalled the
 * same target (the receipt gate passes, hfs_view_advance refuses the moved
 * stamp). HOOK_ADVANCE_CURRENT: it installed the granted cut itself (the
 * reply is current; accepted as an ordinary lease, never published under the
 * old stamp). HOOK_ADVANCE_STOPPED (5q4): only a new recall's STOP landed
 * before the grant (the view left LIVE, its revision unchanged), so the
 * adoption is refused; the rest of that recall runs while the retry waits
 * for LIVE (stopped_recall_finish).
 */
enum retry_hook { HOOK_NONE, HOOK_RECALL_BEFORE, HOOK_RECALL_AFTER, HOOK_FENCE, HOOK_BLOCK, HOOK_STUCK, HOOK_RETIRED_ID, HOOK_PASSED, HOOK_REINSTALL_BLOCKED, HOOK_ADVANCE_REINSTALLED, HOOK_ADVANCE_SAME, HOOK_ADVANCE_CURRENT, HOOK_ADVANCE_STOPPED };
struct host_lease { u64 fence; u8 target; bool active; int sharers, holders; };
static struct host_lease host_leases[64]; // xf4: the advance cases add grants
static unsigned int nr_host_leases, host_release_recalls;
static u64 host_fence=1;
static bool pending_recall;
static enum retry_hook retry_hook;
static unsigned int acquire_calls, stale_targets, nr_queued, queued_at_acquire[64];
static unsigned long acquire_jiffies;
static int leases_live, control_refs;
static struct hfs_lease *granted[64];
static struct hfs_cache_cleanup *queued[64];
static struct hfs_mmap_control control_fixture;
static int provider_leaves;
/* re4: the host's capacity model. While host_tickets_full, every
 * acquisition from host_full_from on is answered BLOCKED;
 * host_always_blocked answers BLOCKED whatever is retired. Every acquisition,
 * BLOCKED included, takes one of HOST_TICKETS ticket numbers
 * (host_tickets_used, admitNew) until a VIEW_RETIRE passes it. VIEW_RETIRE is
 * BLOCKED (retirementBlocked) while a recall runs (host_recall_running, or a
 * release recall pending) or a lease with holders is active (one credential
 * in this model); blocked_until_retires: the recall ends after that many
 * BLOCKED retirements. retire_busy (1h4): that many rounds of another
 * thread (e.g. the REOPENED kick's) hold the real session->retirement mutex
 * (busy_start), so hfs_view_retire_try's trylock fails (-EBUSY, no round
 * ran); a blocking hfs_view_retire waits them out. busy_round_end, as
 * view_wait_hook, ends one per wake-up (every view_wait_step ms); with
 * busy_round_frees the last one advances a floor. Every round, busy or this
 * call's, ends through the actual hfs_retirement_unlock (hfs_view.c: unlock,
 * then view->retirement_releases, then the wake-up; review rounds 1 and 2),
 * as every production holder does; the rest of hfs_view_retire_mode is this
 * host model.
 * retire_ran_busy: that many rounds that run return -EBUSY themselves (a
 * retired ticket still in use). retire_jiffies:
 * a round's duration. The cleanup worker (run_cleanups, the retire work) retires
 * after each packet as hfs_mmap_cleanup does; its calls are counted apart
 * (worker_retires), and test_pause_hook lets it run during a back-off pause.
 */
#define HOST_TICKETS 16U
static bool host_tickets_full, host_always_blocked, host_recall_running, retire_queued, in_worker;
static unsigned int retire_busy, worker_retires;
static bool busy_round_frees;
static unsigned int retire_ran_busy;
static bool reinstall_always; // 1h4: every acquisition is HOOK_REINSTALL_BLOCKED's
static unsigned int host_full_from, retire_calls, retire_blocked_calls, blocked_until_retires;
static unsigned int host_tickets_used;
static unsigned long retire_jiffies;
static struct hfs_mmap_control *hfs_mmap_control_get(struct hfs_view *view)
{ (void)view;control_refs++;return &control_fixture; }
static void hfs_mmap_control_put(struct hfs_mmap_control *control)
{ assert(control==&control_fixture && control_refs>0);control_refs--; }
static void hfs_mmap_cleanup(struct work_struct *work) { (void)work;abort(); }
static bool test_queue_cleanup(struct delayed_work *work)
{
 struct hfs_cache_cleanup *cleanup=container_of(work,struct hfs_cache_cleanup,work);
 if(work==&control_fixture.retire){ // re4: the retire work, queued at most once
  if(retire_queued)return false;
  retire_queued=true;return true;
 }
 for(unsigned int i=0;i<nr_queued;i++)assert(queued[i]!=cleanup); // never queued twice
 assert(nr_queued<ARRAY_SIZE(queued));queued[nr_queued++]=cleanup;return true;
}
static void provider_leave(void *session,void *cookie) { assert(session==test_session && !cookie);provider_leaves++; }
static struct host_lease *host_of(const struct hfs_lease *lease) { return &host_leases[lease->id[0]]; }
/* 5q4: a recall's STOP alone (recall_stop) leaves the view out of LIVE at
 * the same revision; recall_finish runs the rest of that recall.
 */
static void recall_stop(struct hfs_view *view)
{
 recall.b[0]++;
 assert(!hfs_view_stop(view,&generation,&recall,view->sequence+1));
}
static void recall_finish(struct hfs_view *view,struct hfs_json *event)
{
 u64 seq=view->sequence+1;int target=hfs_json_field(event,0,"target");
 assert(!hfs_view_seal(view));
 for(unsigned int i=0;i<nr_host_leases;i++)host_leases[i].active=false;
 assert(!hfs_mmap_install(view,event,target,&recall,seq++,false));
 assert(!hfs_mmap_finish_drained(view));
 assert(!hfs_mmap_install(view,event,target,&recall,seq++,true));
 assert(!hfs_view_reopen(view,&recall,seq));host_fence++;
}
/* A complete recall that installs event's target (as hfs_lease_release's
 * fixture), with the host's lease deactivation and fence advance.
 */
static void target_recall(struct hfs_view *view,struct hfs_json *event)
{
 recall_stop(view);recall_finish(view,event);
}
static void same_target_recall(struct hfs_view *view) { target_recall(view,target_event); }
static unsigned int host_grant(u8 target)
{
 for(unsigned int i=0;i<nr_host_leases;i++)
  if(host_leases[i].active && host_leases[i].fence==host_fence && host_leases[i].target==target){host_leases[i].sharers++;host_leases[i].holders++;return i;}
 assert(nr_host_leases<ARRAY_SIZE(host_leases));
 host_leases[nr_host_leases]=(struct host_lease){.fence=host_fence,.target=target,.active=true,.holders=1};
 return nr_host_leases++;
}
static void host_release(struct host_lease *lease)
{
 assert(lease->holders>0);lease->holders--;
 if(lease->sharers){lease->sharers--;return;}
 for(unsigned int i=0;i<nr_host_leases;i++)
  if(host_leases[i].active && host_leases[i].fence==lease->fence && host_leases[i].target==lease->target){host_release_recalls++;pending_recall=true;return;}
}
/* hfs_lease_acquire_ex's host: -EAGAIN with no lease is BLOCKED (*blocked)
 * or RETIRED_ID (not *blocked).
 */
static bool host_advances, acquire_advance[64];
/* 5q4: the view's phase and revision right after HOOK_ADVANCE_STOPPED's
 * STOP, and the wait hook that finishes that recall (installing the same
 * target) once the retry parks for LIVE.
 */
static enum hfs_view_phase stopped_phase;
static u64 stopped_revision, stopped_before;
static void stopped_recall_finish(void)
{
 struct hfs_view *view=test_session->view;
 if(view->phase!=HFS_VIEW_LIVE)recall_finish(view,target_event);
}
/* xf4: the host's advance grant on its current cut, classified as
 * hfs_lease_acquire_ex does (the actual hfs_lease_decode_target): a
 * candidate (lease->advance) or unadopted for release (-EXDEV).
 */
static int host_advance_grant(struct hfs_session *session,const struct hfs_buf *expected_target,
                              struct hfs_lease *lease)
{
 static struct hfs_view_ticket advance_ticket={.advance=true};
 int err;
 kref_init(&lease->refs);lease->json=advance_json;lease->fence=host_fence;
 err=hfs_lease_decode_target(session,&advance_ticket,advance_json,hfs_json_field(advance_json,0,"target"),
                             expected_target,false,lease);
 assert(!err && !(lease->advance && lease->unadopted) && (lease->unadopted || lease->target_hash[0]==3));
 lease->id[0]=(u8)host_grant(3);
 return lease->unadopted ? -EXDEV : 0;
}
int hfs_lease_acquire_ex(struct hfs_session *session,const struct hfs_cred *cred,
			 const struct hfs_cap *object,const struct hfs_cap *description,
			 u64 offset,bool dirty,const struct hfs_buf *expected_target,
			 bool advance,struct hfs_lease **out,bool *blocked)
{
 struct hfs_view *view=session->view;struct hfs_lease *lease=calloc(1,sizeof(*lease));
 enum retry_hook hook=acquire_calls ? HOOK_NONE : retry_hook;
 assert(session==test_session && cred && !object && !description && !offset && !dirty && blocked);
 assert(expected_target && expected_target->len && lease && acquire_calls<ARRAY_SIZE(granted));
 queued_at_acquire[acquire_calls]=nr_queued;*blocked=false;acquire_advance[acquire_calls]=advance;
 assert(++host_tickets_used<=HOST_TICKETS); // never past the host's ticket budget
 jiffies+=acquire_jiffies;
 if(advance && host_advances){
  int err;
  if(hook==HOOK_ADVANCE_REINSTALLED)target_recall(view,other_target_event);
  else if(hook==HOOK_ADVANCE_SAME)same_target_recall(view);
  else if(hook==HOOK_ADVANCE_CURRENT)target_recall(view,advance_event);
  else if(hook==HOOK_ADVANCE_STOPPED){
   stopped_before=view->revision;recall_stop(view);
   stopped_phase=view->phase;stopped_revision=view->revision;
  }
  advance_capture=view->revision; // the receipt's capture
  err=host_advance_grant(session,expected_target,lease);
  granted[acquire_calls++]=lease;leases_live++;*out=lease;return err;
 }
 if(hook==HOOK_BLOCK){session->bridge_minor=4;session->blocked=true;}
 // A recall runs on the host whatever the next acquisition is answered.
 if(pending_recall || hook==HOOK_RECALL_BEFORE){pending_recall=false;same_target_recall(view);}
 else if(hook==HOOK_FENCE)hfs_view_fence(view);
 else if(hook==HOOK_REINSTALL_BLOCKED || reinstall_always){
  target_recall(view,view->target_hash[0] ? target_event : other_target_event);hfs_view_reopen_acked(view);
 }
 if(host_always_blocked || hook==HOOK_REINSTALL_BLOCKED || reinstall_always ||
    (host_tickets_full && acquire_calls>=host_full_from)){
  free(lease);acquire_calls++;*out=NULL;*blocked=true;return -EAGAIN; // BLOCKED: no lease
 }
 if(hook==HOOK_RETIRED_ID){free(lease);acquire_calls++;*out=NULL;return -EAGAIN;} // no lease
 kref_init(&lease->refs);memcpy(lease->target_hash,view->target_hash,32);
 if(acquire_calls<stale_targets)lease->target_hash[0]^=1;
 lease->id[0]=(u8)host_grant(lease->target_hash[0]);lease->fence=host_of(lease)->fence;
 if(hook==HOOK_RECALL_AFTER || hook==HOOK_PASSED)same_target_recall(view);
 else if(hook==HOOK_STUCK)view->phase=HFS_VIEW_RECALLING;
 lease->unadopted=hook==HOOK_PASSED; // 2f4: release only, as hfs_lease_acquire_ex builds it
 granted[acquire_calls++]=lease;leases_live++;*out=lease;return hook==HOOK_PASSED ? -EXDEV : 0;
}
static bool host_retire_refused(void)
{
 if(host_recall_running || pending_recall)return true;
 for(unsigned int i=0;i<nr_host_leases;i++)if(host_leases[i].active && host_leases[i].holders)return true;
 return false;
}
/* hfs_view_retire's host (re4): a refusal is recorded in
 * view->retire_blocked, as the production pass does; otherwise the tickets
 * retire and their slots are free again (0 only when a floor advanced).
 */
static void host_floor_advance(struct hfs_view *view)
{ host_tickets_used=0;host_tickets_full=false;view->retire_progress++; }
/* 1h4: another thread's rounds start holding the mutex. */
static void busy_start(unsigned int rounds)
{ assert(!retire_busy && rounds);retire_busy=rounds;mutex_lock(&test_session->retirement); }
/* 1h4: another thread's busy round ends (view_wait_hook); the next starts. */
static void busy_round_end(void)
{
 struct hfs_view *view=test_session->view;
 if(!retire_busy)return;
 retire_busy--;
 if(!retire_busy && busy_round_frees)host_floor_advance(view);
 hfs_retirement_unlock(test_session);
 if(retire_busy)mutex_lock(&test_session->retirement);
}
/* 1h4: end the other thread's remaining rounds at once, freeing nothing. */
static void busy_stop(void)
{ if(retire_busy){retire_busy=1;busy_round_frees=false;busy_round_end();} }
/* 1h4 review round 1: what a thread reads that fails its trylock against a
 * round just before that round unlocks (unlock_probe).
 */
static bool unlock_probe;
static long probed_rounds;
static void test_mutex_unlocking(struct mutex *m)
{
 if(!unlock_probe || m!=&test_session->retirement)return;
 assert(!mutex_trylock(m)); // still held: a waiter's try is -EBUSY now
 probed_rounds=atomic_long_read(&test_session->view->retirement_releases);
}
static int host_retire_round(struct hfs_session *session)
{
 jiffies+=retire_jiffies;
 if(host_retire_refused()){
  if(!in_worker)retire_blocked_calls++;
  session->view->retire_blocked=true;
  if(blocked_until_retires && retire_blocked_calls==blocked_until_retires)host_recall_running=false;
  return -EAGAIN;
 }
 session->view->retire_blocked=false;
 if(!host_tickets_used)return -EAGAIN;
 host_floor_advance(session->view);return 0;
}
static int host_retire(struct hfs_session *session,bool *ran)
{
 int err;
 assert(session==test_session);
 if(in_worker)worker_retires++;else retire_calls++;
 assert(retire_calls<1000); // a back-off never runs rounds without bound
 if(ran){ // hfs_view_retire_try
  if(!mutex_trylock(&session->retirement))return -EBUSY;
  *ran=true;
 } else {
  while(retire_busy)busy_round_end(); // hfs_view_retire's mutex_lock waits them out
  mutex_lock(&session->retirement);
 }
 if(retire_ran_busy){retire_ran_busy--;err=-EBUSY;}
 else err=host_retire_round(session);
 hfs_retirement_unlock(session);return err;
}
int hfs_view_retire(struct hfs_session *session) { return host_retire(session,NULL); }
int hfs_view_retire_try(struct hfs_session *session,bool *ran) { *ran=false;return host_retire(session,ran); }
/* hfs_mmap_cleanup's part for an observation packet: release the lease,
 * return the credit and the control reference, free the packet.
 */
static void run_cleanups(void)
{
 for(unsigned int i=0;i<nr_queued;i++) {
  struct hfs_cache_cleanup *cleanup=queued[i];
  assert(cleanup->control==&control_fixture && !cleanup->pending && list_empty(&cleanup->readers));
  if(cleanup->lease){
   assert(!cleanup->lease->published || cleanup->lease->revoked);
   if(!cleanup->lease->released)host_release(host_of(cleanup->lease)); // re4: released at once
   free(cleanup->lease);leases_live--;
  }
  list_del(&cleanup->list);unreserve(test_session,cleanup->credit);free(cleanup);
  in_worker=true;hfs_view_retire(test_session);in_worker=false; // as hfs_mmap_cleanup
  hfs_mmap_control_put(&control_fixture);
 }
 nr_queued=0;
}
static int retry_begin(enum retry_hook hook,unsigned int stale,void **cookie)
{
 static struct inode inode;static int cred;
 retry_hook=hook;stale_targets=stale;acquire_calls=0;host_release_recalls=0;
 retire_calls=retire_blocked_calls=test_sleeps=sync_releases=host_tickets_used=worker_retires=0;
 warning_log[0]=0;
 return hfs_mmap_begin(&inode,false,(const struct hfs_cred *)(void *)&cred,NULL,cookie);
}
/* The published observation holds an active host lease at the view's
 * current stamp.
 */
static void retry_published(struct hfs_view *view,void *cookie)
{
 struct hfs_observation *observation=cookie;
 assert(observation && observation->lease && observation->lease->published);
 assert(host_of(observation->lease)->active && observation->stamp.revision==view->revision);
 assert(view->nr_observations==1);
}
static void retry_end(void *cookie)
{
 unsigned int before=nr_queued;
 hfs_mmap_end(cookie);assert(nr_queued==before+1);run_cleanups();
}
static void retry_no_leaks(int reserved)
{
 struct hfs_view *view=test_session->view;
 // A release recall nobody waited for still runs before the next case, and
 // its REOPENED kick re-sends a refused retirement (hfs_mmap_process); the
 // worker also runs a retire work an observation queued.
 if(pending_recall){pending_recall=false;same_target_recall(view);}
 hfs_mmap_retire_kick(view,true);
 if(retire_queued){
  retire_queued=false;in_worker=true;
  hfs_mmap_retire_work((struct work_struct *)(void *)&control_fixture.retire);in_worker=false;
 }
 assert(!nr_queued && !leases_live && !control_refs && reservations==reserved && !view->retire_blocked);
 assert(list_empty(&control_fixture.cleanup) && !view->nr_observations);
}
/* R15-1's case: a recall completes while VIEW_ACQUIRE is PENDING and the
 * host grants the lease after it. Before ie4 this was -ESTALE. Now the
 * observation acquires again, sharing that lease, and only then releases
 * the first reference, which starts no recall.
 */
static void retry_recall_before_grant(struct hfs_view *view,int reserved)
{
 void *cookie;u64 before=view->revision;
 assert(!retry_begin(HOOK_RECALL_BEFORE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && view->revision>before && !queued_at_acquire[1]);
 assert(granted[0]->id[0]==granted[1]->id[0] && host_of(granted[1])->sharers==1);
 assert(nr_queued==1 && queued[0]->lease==granted[0]);
 assert(strstr(last_warning,"observation re-check failed (view moved past the granted lease); acquiring again before releasing it"));
 run_cleanups();assert(!host_release_recalls && host_of(granted[1])->active);
 retry_end(cookie);assert(provider_leaves==1 && host_release_recalls==1);retry_no_leaks(reserved);
}
/* Review round 1: a recall between the grant and the re-check quiesces the
 * unpublished lease on the host although its target is unchanged. It must
 * not be published: the observation acquires again (a new lease at the new
 * fence) and the quiesced lease's release starts no recall.
 */
static void retry_recall_after_grant(struct hfs_view *view,int reserved)
{
 void *cookie;
 assert(!retry_begin(HOOK_RECALL_AFTER,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && !host_of(granted[0])->active && granted[1]->fence==granted[0]->fence+1);
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !granted[0]->published);
 run_cleanups();assert(!host_release_recalls);
 retry_end(cookie);retry_no_leaks(reserved);
}
/* 2f4 (zq3-r17 R17-1): the observation's VIEW_ACQUIRE returns -EXDEV with
 * a lease that a later recall passed before the view settled. The
 * observation holds it unpublished, acquires again at the new fence and
 * only then queues the passed lease, whose release starts no recall (it is
 * no longer active on the host). Pre-2f4 there was no such return: the
 * session was blocked instead.
 */
static void retry_grant_passed(struct hfs_view *view,int reserved)
{
 void *cookie;
 assert(!retry_begin(HOOK_PASSED,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && !host_of(granted[0])->active && granted[1]->fence==granted[0]->fence+1);
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !granted[0]->published);
 assert(!queued_at_acquire[1] && ((struct hfs_observation *)cookie)->lease==granted[1]);
 assert(strstr(last_warning,"observation re-check failed (view moved past the granted lease); acquiring again before releasing it"));
 run_cleanups();assert(!host_release_recalls);
 retry_end(cookie);retry_no_leaks(reserved);
}
/* The self-recall loop: each operation's final release starts a recall that
 * runs during the next operation's VIEW_ACQUIRE. Each operation needs two
 * acquisitions and its stale reference's release starts no recall, so the
 * recalls never feed back into the same operation.
 */
static void retry_self_recall(struct hfs_view *view,int reserved)
{
 void *cookie;
 for(int i=0;i<3;i++) {
  assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
  assert(acquire_calls==(i?2U:1U) && nr_queued==(i?1U:0U));
  run_cleanups();assert(!host_release_recalls);
  retry_end(cookie);assert(host_release_recalls==1 && pending_recall);
 }
 retry_no_leaks(reserved);
}
/* A grant at another target than the installed one: release and acquire
 * again, the stale lease going only after the retry's own acquisition. The
 * retry's lease is another lineage (another target), so in this model the
 * still-active stale lease is its own lineage's last holder and its release
 * starts a recall; it comes after this observation was published.
 */
static void retry_moved_target(struct hfs_view *view,int reserved)
{
 void *cookie;
 assert(!retry_begin(HOOK_NONE,1,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && !queued_at_acquire[0] && !queued_at_acquire[1]);
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !granted[0]->published);
 assert(((struct hfs_observation *)cookie)->lease==granted[1] && granted[0]->id[0]!=granted[1]->id[0]);
 run_cleanups();assert(host_release_recalls==1);
 retry_end(cookie);retry_no_leaks(reserved);
}
/* Final review S1, kept by re4: a RETIRED_ID (-EAGAIN, no lease, not BLOCKED)
 * is returned at once: no re-check line, no back-off, no retirement, no
 * back-to-back VIEW_ACQUIRE. z25 (PM-1): it is no longer silent; exactly one
 * line, the eagain-exit of hfs_mmap_attempt, names it (the acquisition is a
 * fixture here, so the lease layer's own lines are not printed).
 */
static void retry_host_blocked(int reserved)
{
 void *cookie=(void *)1;unsigned int lines=warnings;
 assert(retry_begin(HOOK_RETIRED_ID,0,&cookie)==-EAGAIN && !cookie && acquire_calls==1);
 assert(nr_queued==1 && !queued[0]->lease && warnings==lines+1 && !test_sleeps && !retire_calls);
 assert(strstr(last_warning," eagain-exit op=observation site=observation-begin number=0 (-EAGAIN)\n"));
 run_cleanups();retry_no_leaks(reserved);
}
/* re4 (zq3-r16 R16-1): the host answers BLOCKED for tickets that a
 * VIEW_RETIRE can free. The observation pauses 50 ms, retires (progress) and
 * acquires again within the same deadline (pre-re4: -EAGAIN at once).
 */
static void retry_blocked_tickets(struct hfs_view *view,int reserved)
{
 void *cookie;unsigned long start=jiffies;
 host_tickets_full=true;host_full_from=0;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && retire_calls==1 && test_sleeps==1 && jiffies-start==50);
 assert(nr_queued==1 && !queued[0]->lease && queued_at_acquire[1]==1);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED by the host (attempt 1); retiring, then retrying after 50 ms if that frees anything"));
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
}
/* R16-1's exact shape: ie4 holds a stale lease while it acquires again and
 * that acquisition is BLOCKED. The held lease is released at once (its
 * release starts a recall, which refuses the first retirement; the completed
 * release is the progress), queued before the next acquisition, and the
 * retirement after the recall frees the tickets. Every packet is queued once.
 * 1h4: that recall runs during the third acquisition, so its BLOCKED comes
 * after a reinstall and is re-checked at once (one spare ticket, no pause);
 * the fourth is BLOCKED on an unchanged view and backs off as before.
 */
static void retry_blocked_held(struct hfs_view *view,int reserved)
{
 void *cookie;
 host_tickets_full=true;host_full_from=1;
 assert(!retry_begin(HOOK_NONE,1,&cookie));retry_published(view,cookie);
 assert(acquire_calls==5 && sync_releases==1 && granted[0]->released && host_release_recalls==1);
 assert(retire_calls==2 && retire_blocked_calls==1 && test_sleeps==2 && !view->retire_blocked);
 assert(!queued_at_acquire[1] && queued_at_acquire[2]==2 && queued_at_acquire[3]==3);
 assert(nr_queued==4 && queued[0]->lease==granted[0] && !granted[0]->published);
 assert(!queued[1]->lease && !queued[2]->lease && !queued[3]->lease);
 assert(((struct hfs_observation *)cookie)->lease==granted[4]);
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);host_full_from=0;
}
/* A host that keeps answering BLOCKED although each retirement advances: at
 * most HFS_BLOCKED_RETRIES_MAX retries (50+100+200 ms), then the host's
 * -EAGAIN with one line; every packet queued once, nothing leaked, and the
 * acquisition fixture asserts the 16-ticket budget throughout.
 */
static void retry_blocked_persistent(int reserved)
{
 void *cookie=(void *)1;unsigned long start=jiffies;
 host_always_blocked=true;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie);
 assert(acquire_calls==HFS_BLOCKED_RETRIES_MAX+1 && nr_queued==acquire_calls);
 assert(retire_calls==3 && test_sleeps==3 && jiffies-start==350);
 for(unsigned int i=0;i<nr_queued;i++)assert(!queued[i]->lease);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, retry limit reached after 4 attempts (-EAGAIN)"));
 host_always_blocked=false;run_cleanups();retry_no_leaks(reserved);
}
/* Review round 1: a BLOCKED that retirement cannot clear is -EAGAIN after one
 * acquisition and one short pause: another observation of the same
 * credentials holds an active lease (retirementBlocked), or the retirement
 * round ran past the deadline. (A busy mutex is waited for since 1h4:
 * retry_blocked_busy_*.)
 */
static void retry_blocked_no_progress(struct hfs_view *view,int reserved)
{
 void *holder,*cookie=(void *)1;unsigned long start;
 assert(!retry_begin(HOOK_NONE,0,&holder));retry_published(view,holder);
 host_tickets_full=true;start=jiffies;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie && acquire_calls==1);
 assert(retire_calls==1 && retire_blocked_calls==1 && test_sleeps==1 && jiffies-start==50);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, no retirement progress after 1 attempts (-EAGAIN)"));
 assert(view->retire_blocked && nr_queued==1);
 run_cleanups();retry_end(holder);retry_no_leaks(reserved);
 retire_jiffies=HFS_VIEW_ENTER_WAIT_MS;host_tickets_full=true;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && acquire_calls==1 && retire_calls==1 && !host_tickets_full);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, deadline exhausted after 1 attempts (-EAGAIN)"));
 retire_jiffies=0;run_cleanups();retry_no_leaks(reserved);
}
/* Final review S1: the BLOCKED attempt's own packet reaches the cleanup
 * worker before the pause ends, and the worker's retirement frees the
 * tickets. The back-off's own try then finds nothing left (-EAGAIN) or the
 * mutex busy (-EBUSY), but the floor advanced since the acquisition
 * (view->retire_progress), so it retries and is granted.
 */
static void retry_blocked_worker(struct hfs_view *view,int reserved)
{
 void *cookie;
 host_tickets_full=true;test_pause_hook=run_cleanups;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && worker_retires==1 && retire_calls==1 && !nr_queued);
 test_pause_hook=NULL;run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
 host_tickets_full=true;test_pause_hook=run_cleanups;busy_start(1);
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && worker_retires==1 && retire_calls==1 && !retire_busy);
 test_pause_hook=NULL;run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
 // 1h4: a busy try without progress yet waits for that round (not another
 // pause, pre-1h4 two); the round ends without freeing, the next try retires.
 host_tickets_full=true;busy_start(1);view_wait_step=100;view_wait_hook=busy_round_end;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && retire_calls==2 && !retire_busy);
 view_wait_step=0;view_wait_hook=NULL;
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
}
/* 1h4 (zq3-r19 R19-1): the acquisition was PENDING while a recall
 * reinstalled another target, and re-admission answers BLOCKED for the old
 * expectation. The retirement mutex stays busy for 500 ms (the REOPENED
 * kick's round). The view moved since the capture, so the BLOCKED is a
 * re-check: acquired again at once at the new target, no pause, no
 * retirement try, 2 host tickets. Pre-1h4 the busy rounds counted as
 * attempts: -EAGAIN after about 0.35 s, 1 ticket. A view reinstalled before
 * every answer still stops at the ticket cap (4 BLOCKED tickets, no pause).
 */
static void retry_blocked_reinstalled(struct hfs_view *view,int reserved)
{
 void *cookie;unsigned long start=jiffies;u64 before=view->revision;
 busy_start(5);view_wait_step=100;view_wait_hook=busy_round_end;
 assert(!retry_begin(HOOK_REINSTALL_BLOCKED,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && host_tickets_used==2 && view->revision>before && view->target_hash[0]==1);
 assert(!test_sleeps && !retire_calls && jiffies==start && retire_busy==5);
 assert(nr_queued==1 && !queued[0]->lease && ((struct hfs_observation *)cookie)->lease==granted[1]);
 assert(strstr(warning_log,"observation re-check failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall); acquiring again at once"));
 assert(!strstr(warning_log,"BLOCKED by the host") && !strstr(warning_log,"busy"));
 view_wait_step=0;view_wait_hook=NULL;busy_stop();
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
 reinstall_always=true;cookie=(void *)1;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie && acquire_calls==HFS_BLOCKED_RETRIES_MAX+1);
 assert(!test_sleeps && !retire_calls && nr_queued==acquire_calls);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, retry limit reached after 4 attempts (-EAGAIN)"));
 reinstall_always=false;run_cleanups();retry_no_leaks(reserved);
 same_target_recall(view);assert(!view->target_hash[0]); // the first target again
}
/* 1h4: a capacity BLOCKED on an unchanged view still needs progress. The
 * retirement mutex is busy for 2 rounds that free nothing, and this call's
 * own try is refused (another observation of the same credentials holds an
 * active lease): -EAGAIN after one acquisition and one pause, with the local
 * busy line apart from the host BLOCKED line. No re-check acquisition.
 * Pre-1h4: each busy try paused again, ending at the retry limit.
 */
static void retry_blocked_busy_capacity(struct hfs_view *view,int reserved)
{
 void *holder,*cookie=(void *)1;unsigned long start;
 assert(!retry_begin(HOOK_NONE,0,&holder));retry_published(view,holder);
 host_tickets_full=true;busy_start(2);view_wait_step=100;view_wait_hook=busy_round_end;start=jiffies;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie && acquire_calls==1);
 assert(test_sleeps==1 && retire_calls==3 && retire_blocked_calls==1 && !retire_busy && jiffies-start==250);
 assert(strstr(warning_log,"observation VIEW_ACQUIRE BLOCKED by the host (attempt 1); retiring, then retrying after 50 ms if that frees anything"));
 assert(strstr(warning_log,"observation VIEW_ACQUIRE BLOCKED (attempt 1): local retirement mutex busy; waiting for its holder (up to 29950 ms)"));
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, no retirement progress after 1 attempts (-EAGAIN)"));
 assert(!strstr(warning_log,"re-check failed") && view->retire_blocked && nr_queued==1);
 view_wait_step=0;view_wait_hook=NULL;
 run_cleanups();retry_end(holder);retry_no_leaks(reserved);
}
/* 1h4: the retirement mutex stays busy for 5 rounds; the fifth advances a
 * floor. The observation waits through them (one pause, no cap), sees the
 * progress right at the wake (no further try) and is granted on its second
 * acquisition. Pre-1h4: the retry limit after 3 busy
 * pauses (-EAGAIN).
 */
static void retry_blocked_busy_rounds(struct hfs_view *view,int reserved)
{
 void *cookie;unsigned long start=jiffies;
 host_tickets_full=true;busy_start(5);busy_round_frees=true;view_wait_step=100;view_wait_hook=busy_round_end;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && retire_calls==5 && !retire_busy && jiffies-start==550); // progress seen at the wake: no sixth try
 assert(strstr(warning_log,"local retirement mutex busy") && !strstr(warning_log,"(attempt 2)"));
 assert(nr_queued==1 && !queued[0]->lease);
 busy_round_frees=false;view_wait_step=0;view_wait_hook=NULL;
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
}
/* 1h4: a retirement round that never ends: the observation waits until the
 * call's deadline and returns the host's -EAGAIN with the deadline line,
 * after one acquisition and one pause. Pre-1h4: the retry limit after 350 ms.
 */
static void retry_blocked_busy_deadline(struct hfs_view *view,int reserved)
{
 void *cookie=(void *)1;unsigned long start=jiffies;
 host_tickets_full=true;busy_start(~0U);view_wait_step=0;view_wait_hook=NULL;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie && acquire_calls==1);
 // One try per HFS_RETIRE_BUSY_SLICE_MS slice of the 29950 ms after the
 // pause (round 2), one local-busy line, none counted.
 assert(test_sleeps==1 && retire_calls==150 && jiffies-start==HFS_VIEW_ENTER_WAIT_MS);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, deadline exhausted after 1 attempts (-EAGAIN)"));
 { const char *first=strstr(warning_log,"local retirement mutex busy");
   assert(first && !strstr(first+1,"local retirement mutex busy")); }
 busy_stop();run_cleanups();retry_no_leaks(reserved);
}
/* 1h4 review round 1: the actual hfs_retirement_unlock increments the
 * release count only after the unlock. A thread whose trylock fails just
 * before the unlock read the count while the round still held the mutex, so
 * the count then differs from what it read and its wait ends. Incremented
 * before the unlock (the first 1h4 commit), the thread would read the new
 * count, fail its trylock, and sleep to its deadline.
 */
static void retire_unlock_order(void)
{
 long before;
 busy_start(2);unlock_probe=true;before=atomic_long_read(&test_session->view->retirement_releases);
 busy_round_end();
 assert(probed_rounds==before && atomic_long_read(&test_session->view->retirement_releases)==before+1);
 busy_round_end();
 assert(probed_rounds==before+1 && atomic_long_read(&test_session->view->retirement_releases)==before+2);
 unlock_probe=false;assert(!retire_busy && mutex_trylock(&test_session->retirement));
 mutex_unlock(&test_session->retirement);
}
/* 1h4 review round 1: a round of this call that ran and returned -EBUSY (a
 * retired ticket still in use) is no held mutex: it counts as an attempt and
 * pauses again, up to the cap (3 pauses, the retry-limit line), instead of
 * looping on the changed round count.
 */
static void retry_blocked_ran_busy(int reserved)
{
 void *cookie=(void *)1;unsigned long start=jiffies;
 host_tickets_full=true;retire_ran_busy=~0U;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && !cookie && acquire_calls==1);
 assert(test_sleeps==3 && retire_calls==3 && jiffies-start==350);
 assert(strstr(last_warning,"observation VIEW_ACQUIRE BLOCKED, retry limit reached after 4 attempts (-EAGAIN)"));
 assert(!strstr(warning_log,"local retirement mutex busy"));
 retire_ran_busy=0;run_cleanups();retry_no_leaks(reserved);
}
/* 1h4 review round 1: the busy round ends while the transport fails. The
 * woken observation checks its stops before trying another round: -ESTALE,
 * one retirement try (not a second round and "no retirement progress").
 */
static void busy_end_transport_failed(void)
{ busy_round_end();test_session->transport_failed=true; }
static void retry_blocked_busy_stop(int reserved)
{
 void *cookie=(void *)1;
 host_tickets_full=true;busy_start(1);view_wait_step=100;view_wait_hook=busy_end_transport_failed;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-ESTALE && !cookie && acquire_calls==1);
 assert(test_sleeps==1 && retire_calls==1 && !retire_busy);
 assert(!strstr(warning_log,"no retirement progress"));
 test_session->transport_failed=false;view_wait_step=0;view_wait_hook=NULL;
 host_tickets_full=false;run_cleanups();retry_no_leaks(reserved);
}
/* 1h4 review round 2: the holder is no view round but ordinary request
 * retirement (hfs_retire) or session destruction, which also hold
 * session->retirement and release it through the actual
 * hfs_retirement_unlock. The waiter wakes when it releases (100 ms in), not
 * at the end of its wait slice, and its own round then frees the tickets.
 * Before round 2 hfs_retire released with a plain mutex_unlock: no count, no
 * wake-up, and the waiter slept to its 30 s deadline (-EAGAIN).
 */
static bool foreign_held;
static void foreign_release(void)
{ if(foreign_held){foreign_held=false;hfs_retirement_unlock(test_session);} }
static void foreign_plain_release(void)
{ if(foreign_held){foreign_held=false;assert(pthread_mutex_unlock(&test_session->retirement.native)==0);} }
static void retry_blocked_foreign_holder(struct hfs_view *view,int reserved)
{
 void *cookie;unsigned long start=jiffies;
 host_tickets_full=true;mutex_lock(&test_session->retirement);foreign_held=true;
 view_wait_step=100;view_wait_hook=foreign_release;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && retire_calls==2 && !foreign_held && jiffies-start==150);
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
 // A holder that released without the helper (none in production) costs
 // one HFS_RETIRE_BUSY_SLICE_MS slice, not the deadline.
 start=jiffies;host_tickets_full=true;mutex_lock(&test_session->retirement);foreign_held=true;
 view_wait_hook=foreign_plain_release;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && test_sleeps==1 && retire_calls==2 && jiffies-start==50+HFS_RETIRE_BUSY_SLICE_MS);
 view_wait_step=0;view_wait_hook=NULL;
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
}
/* oc4's stop conditions end the back-off before any pause or retirement: a
 * fatal signal (-EINTR), transport_failed and a blocked hfs1.4 session
 * (-ESTALE).
 */
static void retry_blocked_stops(struct hfs_view *view,int reserved)
{
 void *cookie=(void *)1;
 host_always_blocked=true;test_fatal_signal=true;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EINTR && !cookie && acquire_calls==1);
 assert(!test_sleeps && !retire_calls && nr_queued==1);
 test_fatal_signal=false;run_cleanups();retry_no_leaks(reserved);
 test_session->transport_failed=true;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-ESTALE && acquire_calls==1 && !test_sleeps && nr_queued==1);
 test_session->transport_failed=false;run_cleanups();retry_no_leaks(reserved);
 assert(retry_begin(HOOK_BLOCK,0,&cookie)==-ESTALE && acquire_calls==1 && !test_sleeps && nr_queued==1);
 test_session->bridge_minor=0;test_session->blocked=false;
 host_always_blocked=false;run_cleanups();retry_no_leaks(reserved);
 assert(view->phase==HFS_VIEW_LIVE);
}
static void run_retire_work(void)
{
 assert(retire_queued);retire_queued=false;
 hfs_mmap_retire_work((struct work_struct *)(void *)&control_fixture.retire);
}
/* A BLOCKED VIEW_RETIRE (a recall runs) is offered again, not only at the
 * next cleanup: after the recall's REOPENED (hfs_mmap_process's forced
 * kick) and by the next observation (at most once per HFS_RETIRE_KICK_MS).
 */
static void retry_blocked_retire(struct hfs_view *view,int reserved)
{
 void *cookie=(void *)1;
 // BLOCKED during a recall: the retirement is refused too, so -EAGAIN at
 // once with the refusal recorded; REOPENED's kick then retires, and the
 // next observation is granted.
 host_tickets_full=true;host_recall_running=true;
 assert(retry_begin(HOOK_NONE,0,&cookie)==-EAGAIN && acquire_calls==1 && view->retire_blocked);
 run_cleanups();host_recall_running=false;
 hfs_mmap_retire_kick(view,true);hfs_mmap_retire_kick(view,true); // a second kick drops its reference
 assert(retire_queued && control_refs==1 && retire_calls==1);
 run_retire_work();assert(retire_calls==2 && !view->retire_blocked && !control_refs && !host_tickets_full);
 hfs_mmap_retire_kick(view,true);assert(!retire_queued && !control_refs); // nothing owed
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==1 && !retire_queued);
 run_cleanups();retry_end(cookie);retry_no_leaks(reserved);
 // Unforced kicks are rate-limited while the refusal persists.
 host_recall_running=true;retire_calls=0;
 assert(hfs_view_retire(test_session)==-EAGAIN && view->retire_blocked);
 jiffies+=HFS_RETIRE_KICK_MS;hfs_mmap_retire_kick(view,false);
 run_retire_work();assert(retire_calls==2 && view->retire_blocked && !control_refs);
 hfs_mmap_retire_kick(view,false);assert(!retire_queued && !control_refs);
 jiffies+=HFS_RETIRE_KICK_MS;hfs_mmap_retire_kick(view,false);assert(retire_queued);
 // A stopping control drops the work's reference without an RPC.
 control_fixture.stopping=true;run_retire_work();
 assert(retire_calls==2 && !control_refs);control_fixture.stopping=false;
 // The next observation (a second later) kicks it before its acquisition.
 host_recall_running=false;jiffies+=HFS_RETIRE_KICK_MS;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(retire_queued && acquire_calls==1 && control_refs==2);
 run_retire_work();assert(retire_calls==1 && control_refs==1);
 retry_end(cookie);retry_no_leaks(reserved);view->retire_blocked=false;
}
/* Refusals keep -ESTALE (a fenced view, a blocked hfs1.4 session, a failed
 * transport), and their one lease is released once.
 */
static void retry_refused(struct hfs_view *view,int reserved)
{
 void *cookie=(void *)1;
 assert(retry_begin(HOOK_FENCE,0,&cookie)==-ESTALE && !cookie);
 assert(acquire_calls==1 && nr_queued==1 && queued[0]->lease==granted[0] && !granted[0]->published);
 run_cleanups();view->phase=HFS_VIEW_LIVE;retry_no_leaks(reserved); // fixture: unfence
 assert(retry_begin(HOOK_BLOCK,0,&cookie)==-ESTALE && acquire_calls==1 && nr_queued==1);
 run_cleanups();test_session->bridge_minor=0;test_session->blocked=false;retry_no_leaks(reserved);
 test_session->transport_failed=true;
 assert(retry_begin(HOOK_NONE,8,&cookie)==-ESTALE && acquire_calls==1 && nr_queued==1);
 run_cleanups();retry_no_leaks(reserved);test_session->transport_failed=false;
}
/* The retries share one HFS_VIEW_ENTER_WAIT_MS deadline: three stale grants
 * 10 s apart, or one recall that never ends, are -ETIMEDOUT with one line,
 * and every attempt's packet is queued exactly once.
 */
static void retry_deadline(struct hfs_view *view,int reserved)
{
 void *cookie;
 acquire_jiffies=10000;
 assert(retry_begin(HOOK_NONE,8,&cookie)==-ETIMEDOUT && acquire_calls==3 && nr_queued==3);
 assert(queued[2]->lease==granted[2] && queued[0]->lease==granted[0] && queued[1]->lease==granted[1]);
 assert(strstr(last_warning,"observation retries exhausted after 3 failed re-checks (-ETIMEDOUT)"));
 run_cleanups();retry_no_leaks(reserved);acquire_jiffies=0;
 view_wait_step=0;
 assert(retry_begin(HOOK_STUCK,0,&cookie)==-ETIMEDOUT && acquire_calls==1 && nr_queued==2);
 assert(queued[0]->lease==granted[0] && !queued[1]->lease);
 assert(strstr(last_warning,"observation retries exhausted after 1 failed re-checks"));
 run_cleanups();view->phase=HFS_VIEW_LIVE;retry_no_leaks(reserved); // fixture: end the recall
}
/* hfs_attr_install's cache-observation re-check: a request stamped before a
 * recall that reinstalled the same target is re-stamped and installs; a
 * moved target asks for a re-issue (-HFS_ETARGET_MOVED) without an entry
 * held; a fenced view is -ESTALE without a line.
 */
static void retry_attr(struct hfs_view *view)
{
 struct hfs_request request={0};void *cookie;unsigned int lines;
 assert(!hfs_view_snapshot_target(view,&request.view_stamp,request.view_target));
 same_target_recall(view);
 assert(hfs_view_enter(view,&request.view_stamp,false,&cookie)==-ESTALE);
 assert(!hfs_attr_restamp(test_session,view,&request,&cookie) && cookie && view->active==1);
 assert(strstr(last_warning,"attribute re-check failed (recall completed at the same target); re-stamped"));
 hfs_view_leave(cookie);
 request.view_target[0]^=1;
 assert(hfs_attr_restamp(test_session,view,&request,&cookie)==-HFS_ETARGET_MOVED && !cookie && !view->active);
 assert(strstr(last_warning,"(target moved); not installed, re-issuing"));
 view->phase=HFS_VIEW_FENCED;lines=warnings;
 assert(hfs_attr_restamp(test_session,view,&request,&cookie)==-ESTALE && !cookie && warnings==lines);
 view->phase=HFS_VIEW_LIVE; // fixture: unfence
}
/* hfs_attr_enter: a mutation's delayed result with a stale stamp is skipped
 * (1); a cache observation's same-target recall is re-stamped (0).
 */
static void retry_attr_enter(struct hfs_view *view)
{
 struct hfs_request request={.view_stamped=true};struct inode inode={0};void *cookie;
 assert(!hfs_view_snapshot_target(view,&request.view_stamp,request.view_target));
 same_target_recall(view);
 assert(hfs_attr_enter(&inode,test_session,view,&request,&cookie)==1);
 request.cache_observation=true;
 assert(!hfs_attr_enter(&inode,test_session,view,&request,&cookie) && cookie);
 hfs_view_leave(cookie);
}
/* Final review S2: a LOOKUP whose target moved is re-issued; its first
 * result's host lookup count must be balanced by a FORGET, not dropped.
 */
static unsigned int cap_frees,cred_frees,nr_forgets_queued;
static struct hfs_forget *forgets_queued[4];
static void hfs_cap_free(struct hfs_cap *cap) { (void)cap;cap_frees++; }
static void hfs_cred_free(struct hfs_cred *cred) { (void)cred;cred_frees++; }
static void hfs_forget_work(struct work_struct *work) { (void)work;abort(); }
static bool test_queue_forget(struct work_struct *work)
{
 assert(nr_forgets_queued<ARRAY_SIZE(forgets_queued));
 forgets_queued[nr_forgets_queued++]=container_of(work,struct hfs_forget,work);return true;
}
/* et4: every seed holds its FORGET unit, as hfs_inode_get moves it there. */
static struct hfs_inode_seed forget_seed(struct hfs_cap *cap)
{
 struct hfs_forget *forget=calloc(1,sizeof(*forget));
 assert(forget);INIT_LIST_HEAD(&forget->list);forget->cap=cap;forget->count=1;
 forget->issuer=(struct hfs_cred *)(void *)cap; // an opaque non-NULL issuer
 forget->unit=calloc(1,sizeof(*forget->unit));assert(forget->unit);
 return (struct hfs_inode_seed){.forget=forget,.cap=cap,.issuer=forget->issuer};
}
/* The queued FORGETs ran: each drops its record, balancing one lookup, and
 * (et4) uses the unit the record carried to the worker. */
static void forgets_sent(unsigned int expected)
{
 assert(nr_forgets_queued==expected);
 for(unsigned int i=0;i<nr_forgets_queued;i++) {
  struct hfs_forget *forget=forgets_queued[i];
  assert(forget->count==1 && forget->session==test_session && !forget->next && forget->unit);
  list_del(&forget->list);free(forget->unit);free(forget);
 }
 nr_forgets_queued=0;assert(list_empty(&test_session->forgets));
}
static void retry_lookup_forget(void)
{
 static struct hfs_cap cap;struct hfs_inode node={0};struct hfs_inode_seed seed;
 struct hfs_session *session=test_session;
 INIT_LIST_HEAD(&session->forgets);INIT_LIST_HEAD(&node.view_list);
 // A new inode: the moved LOOKUP's record is linked, and iget_failed's
 // eviction sends its FORGET at once; nothing is freed unsent.
 seed=forget_seed(&cap);node.forget=seed.forget;node.inode.i_state=I_NEW;
 hfs_inode_get_fail(&node.inode,&seed,session,-HFS_ETARGET_MOVED);
 assert(!cap_frees && !cred_frees && !node.forget && !unit_puts);forgets_sent(1);
 // Any other failure of a new inode drops the unlinked seed without FORGET;
 // et4 (P5): its eviction returns the unused unit.
 seed=forget_seed(&cap);node.forget=seed.forget;
 hfs_inode_get_fail(&node.inode,&seed,session,-ESTALE);
 assert(cap_frees==1 && cred_frees==1 && !nr_forgets_queued && unit_puts==1);
 // An existing inode keeps the moved LOOKUP's record with its own; its
 // eviction sends both FORGETs: two lookups, two FORGETs.
 struct hfs_inode_seed first=forget_seed(&cap);
 node.inode.i_state=0;node.inode.refs=2;node.forget=first.forget;
 hfs_inode_link_forget(&node.inode,first.forget,session);
 seed=forget_seed(&cap);
 hfs_inode_get_fail(&node.inode,&seed,session,-HFS_ETARGET_MOVED);
 assert(node.inode.refs==1 && node.forget==seed.forget && seed.forget->next==first.forget);
 assert(cap_frees==1 && !nr_forgets_queued && unit_puts==1);
 hfs_evict_inode(&node.inode);forgets_sent(2);
 // An existing inode's other failure frees the seed it never linked;
 // et4 (P4): with its unit.
 seed=forget_seed(&cap);node.inode.refs=1;
 hfs_inode_get_fail(&node.inode,&seed,session,-ESTALE);
 assert(!node.inode.refs && cap_frees==2 && cred_frees==2 && !nr_forgets_queued && unit_puts==2);
 // et4 (P5): a ROOT record (count 0) sends no FORGET and holds no unit; an
 // unlinked record evicted with count 0 returns its unit.
 seed=forget_seed(&cap);seed.forget->count=0;node.forget=seed.forget;node.inode.i_state=0;
 hfs_inode_link_forget(&node.inode,seed.forget,session);
 hfs_evict_inode(&node.inode);
 assert(!nr_forgets_queued && unit_puts==3 && cap_frees==3 && list_empty(&session->forgets));
}
/* hfs_reissue: only -HFS_ETARGET_MOVED is re-issued, until the deadline, a
 * failed transport or a fatal signal.
 */
static void retry_reissue(struct hfs_session *session)
{
 int err=-ESTALE;unsigned long deadline=jiffies+10;
 assert(!hfs_reissue(session,&err,deadline,"GETATTR") && err==-ESTALE);
 err=-HFS_ETARGET_MOVED;assert(hfs_reissue(session,&err,deadline,"GETATTR"));
 session->transport_failed=true;
 assert(!hfs_reissue(session,&err,deadline,"GETATTR") && err==-ESTALE);session->transport_failed=false;
 err=-HFS_ETARGET_MOVED;test_fatal_signal=true;
 assert(!hfs_reissue(session,&err,deadline,"LOOKUP") && err==-EINTR);test_fatal_signal=false;
 err=-HFS_ETARGET_MOVED;jiffies=deadline;
 assert(!hfs_reissue(session,&err,deadline,"LOOKUP") && err==-ETIMEDOUT);
 assert(strstr(last_warning,"LOOKUP re-issues exhausted after the view target kept moving (-ETIMEDOUT)"));
}
/* xf4: the observation path of a guest-requested view advance. tj4
 * (zq3-r20): the main inode (test_inode) stays registered throughout, never
 * mmapped, as the mount root of every live mount is; the view is cacheless
 * all the same. Every case restores the first target and that registration.
 */
static struct hfs_inode *test_inode;
static void advance_registered(struct hfs_view *view)
{
 assert(view->nr_mappings==1 && !view->nr_mmapped && !test_inode->view_mmapped);
 assert(!list_empty(&test_inode->view_list));
}
static void advance_begin(void)
{
 advance_registered(test_session->view);
 advance_supported=host_advances=true;advance_verify_err=0;advance_verifies=0;
}
static void advance_finish(struct hfs_view *view,int reserved)
{
 retry_no_leaks(reserved);
 advance_supported=host_advances=false;
 if(view->target_hash[0])same_target_recall(view);
 assert(!view->target_hash[0] && !test_session->blocked);
 assert(!hfs_view_register_inode(&test_inode->inode)); // idempotent, or after an eviction
 advance_registered(view);
}
/* A cacheless view requests advance and adopts the grant on the host's
 * current cut in the same syscall: one acquisition, no recall, the target
 * switched, revision + 1, the observation re-stamped and published. tj4:
 * with the never-mmapped inode registered before, during and after.
 */
static void retry_advance_adopted(struct hfs_view *view,int reserved)
{
 void *cookie;u64 before=view->revision,fence=host_fence;
 struct hfs_observation *observation;
 advance_begin();
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 observation=cookie;
 assert(acquire_calls==1 && acquire_advance[0] && advance_verifies==2); // decode, adoption
 assert(view->revision==before+1 && view->target_hash[0]==3 && host_fence==fence && !nr_queued);
 assert(view->target.len==7 && !memcmp(view->target.data,"{\"t\":3}",7));
 assert(observation->lease==granted[0] && !granted[0]->advance && !granted[0]->unadopted);
 assert(observation->target.len==7 && !memcmp(observation->target.data,"{\"t\":3}",7));
 advance_registered(view);
 retry_end(cookie);advance_finish(view,reserved);
}
/* Annotation (b) of the host review: a readmitted PENDING advance ticket
 * granted after a recall. Another target reinstalled: the receipt gate
 * refuses it (-EXDEV, unadopted, no block). The same target reinstalled:
 * the receipt gate passes but hfs_view_advance refuses the moved stamp.
 * Either way the lease is never published and is released after the next
 * acquisition. 3q4 (zq3-r27 R27-2): the refusal came from the reinstall
 * since the capture, not from the view, so it does not set no_advance: the
 * retry captures the reinstalled view, requests advance again and adopts
 * the host's current cut (before 3q4 it went without advance, and when the
 * cut had moved after the recall's install the host paid an EXPECTED_TARGET
 * recall for it, as in zq3-r27).
 */
static void retry_advance_refused(struct hfs_view *view,int reserved,enum retry_hook hook)
{
 void *cookie;
 struct hfs_observation *observation;
 advance_begin();
 assert(!retry_begin(hook,0,&cookie));retry_published(view,cookie);
 observation=cookie;
 assert(acquire_calls==2 && acquire_advance[0] && acquire_advance[1]);
 assert(!granted[0]->advance && !granted[0]->published && observation->lease==granted[1]);
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !test_session->blocked);
 assert(view->target_hash[0]==3 && !granted[1]->advance && !granted[1]->unadopted);
 if(hook==HOOK_ADVANCE_CURRENT){
  // Current for the view: an ordinary verified lease, held because the
  // observation's stamp predates the recall; the retry advances again
  // and gets its own expected target (decode, then the retry's grant is
  // already current: ordinary, no adoption).
  assert(!granted[0]->unadopted && advance_verifies==1U);
  assert(strstr(warning_log,"view moved past the granted lease"));
 } else {
  // The refused advance, then the retry's candidate decode and adoption.
  assert(granted[0]->unadopted);
  assert(advance_verifies==(hook==HOOK_ADVANCE_SAME ? 2U : 1U)+2U);
  assert(strstr(warning_log,"advance not adopted (view reinstalled since the capture); releasing that lease and acquiring again with advance"));
 }
 run_cleanups();retry_end(cookie);advance_finish(view,reserved);
}
/* 5q4 (3q4 review): the refusal arrives after a new recall's STOP and
 * before any install, so the view is out of LIVE at the captured revision
 * and hfs_mmap_reinstalled alone sees no move. That refusal still belongs to
 * a view that is moving: the retry waits for LIVE (the recall finishes in
 * stopped_recall_finish), captures the recall's install and must request
 * advance again, adopting the host's current cut. Before 5q4 it set
 * no_advance and went without, so a cut that moved after INSTALL_FINAL
 * cost an EXPECTED_TARGET recall, as in R27-2.
 */
static void retry_advance_refused_stopped(struct hfs_view *view,int reserved)
{
 void *cookie;
 struct hfs_observation *observation;
 advance_begin();
 view_wait_step=1;view_wait_hook=stopped_recall_finish;
 assert(!retry_begin(HOOK_ADVANCE_STOPPED,0,&cookie));retry_published(view,cookie);
 view_wait_step=0;view_wait_hook=NULL;
 observation=cookie;
 assert(stopped_phase!=HFS_VIEW_LIVE && stopped_revision==stopped_before);
 assert(acquire_calls==2 && acquire_advance[0] && acquire_advance[1]);
 assert(granted[0]->unadopted && !granted[0]->advance && !granted[0]->published);
 assert(observation->lease==granted[1] && !granted[1]->advance && !granted[1]->unadopted);
 assert(view->target_hash[0]==3 && advance_verifies==3U); // refused check, then decode and adoption
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !test_session->blocked);
 assert(strstr(warning_log,"advance not adopted (view left LIVE since the capture); releasing that lease and acquiring again with advance"));
 run_cleanups();retry_end(cookie);advance_finish(view,reserved);
}
/* 3q4: a refusal on a view that did not move since the capture (here the
 * native check refuses the candidate) still sets no_advance: the retry goes
 * without advance, so a persistent refusal costs one extra round trip, never
 * a loop of advance grants up to the deadline. 5q4: the view stays LIVE
 * throughout, so neither the reinstalled nor the left-LIVE line is logged.
 */
static void retry_advance_refused_unmoved(struct hfs_view *view,int reserved)
{
 void *cookie;
 u64 before=view->revision;
 advance_begin();
 advance_verify_err=-ESTALE;
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==2 && acquire_advance[0] && !acquire_advance[1]);
 assert(granted[0]->unadopted && !granted[0]->published && ((struct hfs_observation *)cookie)->lease==granted[1]);
 assert(view->revision==before && !view->target_hash[0] && advance_verifies==1U);
 assert(nr_queued==1 && queued[0]->lease==granted[0] && !test_session->blocked);
 assert(strstr(warning_log,"advance not adopted (view moved or not a candidate); releasing that lease and acquiring without advance"));
 assert(view->phase==HFS_VIEW_LIVE && !strstr(warning_log,"acquiring again with advance"));
 advance_verify_err=0;
 run_cleanups();retry_end(cookie);advance_finish(view,reserved);
}
/* A view with mmap pages, an mmapped inode, or a provider that cannot
 * verify an advance never requests one (today's request bytes). tj4: the
 * inode's mmap mark (hfs_view_mmap_inode, as hfs_mmap_file sets it) alone
 * withholds advance while its VMA lives; here its eviction (hfs_evict_inode)
 * clears it, after the VMA closed (wj4: a cacheless test with no VMA and no
 * page left drops it too, view/'s advance_unmark_checks).
 */
static void retry_advance_never(struct hfs_view *view,int reserved)
{
 void *cookie;
 host_advances=advance_supported=true;advance_verifies=0;
 assert(!hfs_view_mmap_inode(&test_inode->inode) && view->nr_mmapped==1);
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie); // inode mmapped
 assert(acquire_calls==1 && !acquire_advance[0] && !advance_verifies && !view->target_hash[0]);
 retry_end(cookie);retry_no_leaks(reserved);
 // A mapped page of the mmap cache (the cached page alone is view/'s case).
 clean_page(view,test_inode->inode.i_mapping,0);
 assert(view->nr_cached==1 && view->nr_mappings==1);
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==1 && !acquire_advance[0] && !advance_verifies);
 retry_end(cookie);retry_no_leaks(reserved);
 if(view->nr_cached)assert(!hfs_mmap_pressure(view,true)); // a recall may have dropped it
 assert(!view->nr_cached && view->nr_mmapped==1);
 hfs_view_vma_close(&test_inode->inode); // munmap, then its eviction
 hfs_view_unregister_inode(&test_inode->inode);
 assert(!view->nr_mappings && !view->nr_mmapped && !test_inode->view_mmapped);
 assert(!hfs_view_register_inode(&test_inode->inode)); // looked up again: unmapped
 advance_supported=false; // cacheless, but no provider check
 assert(!retry_begin(HOOK_NONE,0,&cookie));retry_published(view,cookie);
 assert(acquire_calls==1 && !acquire_advance[0]);
 retry_end(cookie);
 advance_finish(view,reserved);
}
static void retry_advance_checks(struct hfs_view *view,int reserved)
{
 retry_advance_adopted(view,reserved);
 retry_advance_refused(view,reserved,HOOK_ADVANCE_REINSTALLED);
 retry_advance_refused(view,reserved,HOOK_ADVANCE_SAME);
 retry_advance_refused(view,reserved,HOOK_ADVANCE_CURRENT);
 retry_advance_refused_stopped(view,reserved);
 retry_advance_refused_unmoved(view,reserved);
 retry_advance_never(view,reserved);
}
static void observation_retry_checks(struct hfs_session *session)
{
 struct hfs_view *view=session->view;int reserved=atomic_load(&reservations);
 spin_lock_init(&control_fixture.lock);INIT_LIST_HEAD(&control_fixture.cleanup);control_fixture.view=view;
 assert(view->phase==HFS_VIEW_LIVE && view->target.len && !view->active && !view->nr_observations);
 retry_recall_before_grant(view,reserved);
 retry_recall_after_grant(view,reserved);
 retry_grant_passed(view,reserved);
 retry_self_recall(view,reserved);
 retry_moved_target(view,reserved);
 retry_host_blocked(reserved);
 retry_blocked_tickets(view,reserved);
 retry_blocked_held(view,reserved);
 retry_blocked_persistent(reserved);
 retry_blocked_no_progress(view,reserved);
 retry_blocked_worker(view,reserved);
 retry_blocked_reinstalled(view,reserved);
 retry_blocked_busy_capacity(view,reserved);
 retry_blocked_busy_rounds(view,reserved);
 retry_blocked_busy_deadline(view,reserved);
 retire_unlock_order();
 retry_blocked_ran_busy(reserved);
 retry_blocked_busy_stop(reserved);
 retry_blocked_foreign_holder(view,reserved);
 retry_blocked_stops(view,reserved);
 retry_blocked_retire(view,reserved);
 retry_refused(view,reserved);
 retry_deadline(view,reserved);
 retry_attr(view);
 retry_attr_enter(view);
 retry_lookup_forget();
 retry_reissue(session);
 retry_advance_checks(view,reserved);
}
/* 2f4 (zq3-r17 R17-1): the actual hfs_view_exchange on a GRANTED reply that
 * is verified but not current. The host grants a PENDING VIEW_ACQUIRE lazily
 * on the first VIEW_QUERY after the recall (readmit, tickets.go), right after
 * it accepted this mount's REOPENED ACK; the guest raises its fence only when
 * that ACK's reply arrives. Fixtures: xq_steps is the host's answer per
 * exchange (a re-sent VIEW_QUERY of a GRANTED ticket repeats the stored
 * reply); hfs_control_flagged captures the view at send as
 * hfs_received_capture does; test_received_source_ex is a model of patch
 * 0005's receipt (hfs_received_source_current: a lease is current at the
 * mount's fence, at the captured revision and phase, LIVE or UNBOUND; a
 * reservation or entry while QUIESCENT/STOPPED); xq_fence is the mount's
 * current_fence; view_wait_hook plays the REOPENED ACK's reply
 * (hfs_view_reopen_acked) while the exchange waits.
 */
struct xq_step { const char *status; const char *source; u64 fence; void (*hook)(struct hfs_view *); };
/* xf4: when set, every lease carries this target ({"fence":N,"target":T}). */
static const char *xq_target;
static const struct xq_step *xq_steps;
static unsigned int xq_nr, xq_calls, xq_source_calls, xq_blocks;
static u64 xq_fence, xq_capture_revision;
static enum hfs_view_phase xq_capture_phase;
static bool xq_unverified, xq_never_current;
static int xq_block_err;
static struct hfs_view_ticket xq_ticket;
static struct hfs_view_family xq_family;
/* ch4: with xq_full_lease the lease is a complete GRANTED lease of
 * xq_domain/xq_scope for a READ DOMAIN acquisition, target xq_target, whose
 * id is the actual hfs_json_hash_fields of its other fields, as
 * hfs_lease_decode_check requires.
 */
static bool xq_full_lease;
static struct hfs_json *xq_domain_json;
static struct hfs_cap xq_domain;
static const char xq_scope[]="{\"scope\":1}";
#define XQ_LEASE_FIELDS "access,credential_hash,domain,fence,mode,revision,scope,target"
static void xq_full_lease_text(char *out,size_t size,u64 fence)
{
 static const char zero[]="0000000000000000000000000000000000000000000000000000000000000000";
 char head[512],hex[65];struct hfs_json *json;u8 id[32];unsigned int i;
 snprintf(head,sizeof(head),"{\"access\":{\"kind\":\"DOMAIN\"},\"credential_hash\":\"%s\",\"domain\":%.*s,"
          "\"fence\":%llu",zero,(int)xq_domain_json->len,xq_domain_json->data,(unsigned long long)fence);
 assert(snprintf(out,size,"%s,\"mode\":\"READ\",\"revision\":1,\"scope\":%s,\"target\":%s}",
                 head,xq_scope,xq_target)<(int)size);
 assert(!hfs_json_parse(out,strlen(out),&json) && !hfs_json_hash_fields(json,0,XQ_LEASE_FIELDS,id));
 hfs_json_free(json);
 for(i=0;i<32;i++)snprintf(hex+2*i,3,"%02x",id[i]);
 assert(snprintf(out,size,"%s,\"id\":\"%s\",\"mode\":\"READ\",\"revision\":1,\"scope\":%s,\"target\":%s}",
                 head,hex,xq_scope,xq_target)<(int)size);
}
int hfs_control_flagged(struct hfs_session *session,const char *operation,const struct hfs_buf *payload,
                        bool control,bool after_block,struct hfs_json **out)
{
 const struct xq_step *step;char text[1024],source[640];struct hfs_view *view=session->view;
 assert(session==test_session && xq_calls<xq_nr && !after_block);
 step=&xq_steps[xq_calls];
 if(xq_ticket.admitted)assert(!strcmp(operation,"VIEW_QUERY") && payload==&xq_ticket.query && control);
 else assert(!strcmp(operation,xq_ticket.operation) && payload==&xq_ticket.payload);
 xq_capture_revision=view->revision;xq_capture_phase=view->phase; // hfs_received_capture
 if(step->hook)step->hook(view);
 xq_calls++;
 if(xq_full_lease)xq_full_lease_text(source,sizeof(source),step->fence);
 else if(xq_target)snprintf(source,sizeof(source),"{\"fence\":%llu,\"target\":%s}",(unsigned long long)step->fence,xq_target);
 else snprintf(source,sizeof(source),"{\"fence\":%llu}",(unsigned long long)step->fence);
 assert(snprintf(text,sizeof(text),"{\"payload\":{\"entry\":%s,\"lease\":%s,\"reservation\":%s,\"status\":\"%s\"}}",
          step->source && !strcmp(step->source,"entry")?source:"null",
          step->source && !strcmp(step->source,"lease")?source:"null",
          step->source && !strcmp(step->source,"reservation")?source:"null",step->status)<(int)sizeof(text));
 return hfs_json_parse(text,strlen(text),out);
}
static int hfs_ticket_reply(struct hfs_view_ticket *ticket,const struct hfs_json *json,int payload,const char *wire_operation)
{
 assert(ticket==&xq_ticket && payload==hfs_json_field(json,0,"payload"));
 assert(!strcmp(wire_operation,ticket->admitted?"VIEW_QUERY":ticket->operation));
 return 0;
}
bool hfs_after_block_operation(const char *operation)
{ assert(!strcmp(operation,"VIEW_ACQUIRE") || !strcmp(operation,"DIRTY_RESERVE"));return false; }
u64 hfs_controlled_current_fence(struct hfs_session *session) { assert(session==test_session);return xq_fence; }
int hfs_session_poll_halt(struct hfs_session *session,bool exempt)
{ return session->transport_failed || (session->blocked && !exempt) ? -EHOSTDOWN : 0; }
void hfs_session_block(struct hfs_session *session,const char *reason,const char *operation,int err)
{ assert(!strcmp(reason,"uncertain view ticket") && operation);session->blocked=true;xq_blocks++;xq_block_err=err; }
static int test_received_source_ex(struct hfs_session *session,const struct hfs_json *json,int token,bool *not_current)
{
 struct hfs_view *view=session->view;int body=hfs_json_field(json,0,"payload"),lease=hfs_json_field(json,body,"lease");
 bool captured=view->revision==xq_capture_revision && view->phase==xq_capture_phase,fresh;u64 fence=0;
 *not_current=false;xq_source_calls++;
 assert(session->bridge_minor==4 && token>=0);
 if(xq_unverified)return -EKEYREJECTED;
 if(token==lease){
  assert(!hfs_json_u64(json,hfs_json_field(json,lease,"fence"),&fence));
  fresh=captured && fence==xq_fence && (view->phase==HFS_VIEW_LIVE || view->phase==HFS_VIEW_UNBOUND);
 } else fresh=captured && (view->phase==HFS_VIEW_QUIESCENT || view->phase==HFS_VIEW_STOPPED);
 if(fresh && !xq_never_current)return 0;
 *not_current=true;return -ESTALE;
}
static unsigned long xq_acks_at; // view_wait_sleeps at which the ACK's reply arrives
static u64 xq_acked_fence;       // the fence that ACK raises the mount to
static void xq_ack_hook(void)
{
 struct hfs_view *view=test_session->view;
 if(view_wait_sleeps!=xq_acks_at)return;
 if(view->phase!=HFS_VIEW_LIVE){view->phase=HFS_VIEW_LIVE;view->revision++;} // the REOPEN
 xq_fence=xq_acked_fence;hfs_view_reopen_acked(view);
}
static void xq_reopened_in_flight(struct hfs_view *view) { view->revision++; }
static void xq_recall_in_flight(struct hfs_view *view) { view->phase=HFS_VIEW_RECALLING;view->revision++; }
static void xq_setup(const char *operation,bool admitted,const struct xq_step *steps,unsigned int nr,u64 fence)
{
 memset(&xq_ticket,0,sizeof(xq_ticket));memset(&xq_family,0,sizeof(xq_family));
 mutex_init(&xq_family.dispatch);xq_ticket.family=&xq_family;xq_ticket.session=test_session;
 xq_ticket.number=1;xq_ticket.control=hfs_view_command_control_family(operation);xq_ticket.bound=true;
 xq_ticket.admitted=admitted;strcpy(xq_ticket.operation,operation);
 assert(!hfs_buf_init(&xq_ticket.payload,64) && !hfs_buf_init(&xq_ticket.query,64));
 hfs_buf_literal(&xq_ticket.payload,"{}");hfs_buf_literal(&xq_ticket.query,"{\"request\":1}");
 xq_steps=steps;xq_nr=nr;xq_calls=xq_source_calls=xq_blocks=0;xq_block_err=0;xq_fence=fence;
 xq_unverified=xq_never_current=false;xq_acks_at=0;xq_target=NULL;view_wait_sleeps=0;view_wait_step=10;view_wait_hook=xq_ack_hook;
 test_session->bridge_minor=4;test_session->blocked=false;warnings=0;
}
static int xq_run(struct hfs_json **response)
{
 return hfs_view_exchange(test_session,&xq_ticket,xq_ticket.operation,&xq_ticket.payload,response);
}
static bool xq_granted(const struct hfs_json *json)
{ return json && hfs_json_is(json,hfs_json_field(json,0,"status"),"\"GRANTED\""); }
static void xq_teardown(struct hfs_json *response)
{
 hfs_json_free(response);hfs_json_free(xq_ticket.response);hfs_json_free(xq_ticket.initial_response);
 hfs_buf_free(&xq_ticket.payload);hfs_buf_free(&xq_ticket.query);
 assert(!pthread_mutex_destroy(&xq_family.dispatch.native));
 view_wait_hook=NULL;view_wait_step=0;view_wait_fatal=false;
 test_session->bridge_minor=0;test_session->blocked=false;test_session->transport_failed=false;
 test_session->view->phase=HFS_VIEW_LIVE;
}
/* R17-1's shape: PENDING, then a GRANTED at fence 6 while the mount is still
 * at 5 (the host accepted the REOPENED ACK; its reply is not back yet). The
 * exchange waits for the ACK's reply, queries again and gets the same
 * stored GRANTED, now current. Pre-2f4: blocked by "uncertain view ticket".
 */
static void xq_grant_before_fence(void)
{
 static const struct xq_step steps[]={{"PENDING",NULL,0,NULL},{"GRANTED","lease",6,NULL},{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;unsigned long start=jiffies;
 xq_setup("VIEW_ACQUIRE",false,steps,3,5);xq_acks_at=3;xq_acked_fence=6;
 assert(!xq_run(&response) && xq_granted(response) && xq_calls==3 && xq_source_calls==2);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && xq_granted(xq_ticket.response) && !xq_blocks && !test_session->blocked);
 assert(view_wait_sleeps==3 && jiffies-start>=30 && jiffies-start<100 && warnings==1);
 assert(strstr(last_warning,"VIEW_ACQUIRE GRANTED at fence 6 is not current (mount fence 5, view LIVE); querying again once the view settles"));
 assert(hfs_json_is(xq_ticket.initial_response,hfs_json_field(xq_ticket.initial_response,0,"status"),"\"PENDING\""));
 xq_teardown(response);
}
/* The GRANTED was captured at the revision before this mount's REOPEN (the
 * reopen happened while it was in flight), the fence already matches: query
 * again at once, no wait; the fresh capture makes it current.
 */
static void xq_grant_old_revision(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,xq_reopened_in_flight},{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;
 xq_setup("VIEW_ACQUIRE",true,steps,2,6);
 assert(!xq_run(&response) && xq_granted(response) && xq_calls==2 && !view_wait_sleeps);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && !xq_blocks && warnings==1);
 xq_teardown(response);
}
/* Not current at consumption: the reply left the host current, but a later
 * recall started before the guest consumed it and its REOPENED ACK raised
 * the mount past the lease's fence. The lease is handed out with -EXDEV
 * (ie4 releases and acquires again), the ticket is terminal, not uncertain,
 * and the session is not blocked. A mount already past the fence returns
 * -EXDEV without waiting.
 */
static void xq_grant_passed(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,xq_recall_in_flight}};
 struct hfs_json *response=NULL;
 xq_setup("VIEW_ACQUIRE",true,steps,1,6);xq_acks_at=2;xq_acked_fence=7;
 assert(xq_run(&response)==-EXDEV && xq_granted(response) && xq_calls==1 && view_wait_sleeps==2);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && xq_granted(xq_ticket.response) && !xq_blocks && !test_session->blocked);
 assert(strstr(last_warning,"VIEW_ACQUIRE GRANTED at fence 6 was passed by a later recall; releasing it and acquiring again (-EXDEV)"));
 xq_teardown(response);response=NULL;
 xq_setup("VIEW_ACQUIRE",true,steps,1,7);
 assert(xq_run(&response)==-EXDEV && xq_granted(response) && !view_wait_sleeps && !xq_blocks);
 xq_teardown(response);
}
/* No REOPENED ACK reply within the exchange's 30 s: -ETIMEDOUT, a fatal
 * signal (-EINTR), a blocked session or a failed transport (-EHOSTDOWN, not
 * -ESTALE, which hfs_lease_acquire_ex would block on: review 1) stop the
 * wait without a block. The verified GRANTED is still handed out in the
 * response with the ticket terminal, not uncertain: the host holds that
 * lease and its release credit, so the caller must release it.
 */
static void xq_stop_case(int expected,bool timed)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;unsigned long start=jiffies;
 xq_setup("VIEW_ACQUIRE",true,steps,1,5);
 if(expected==-EINTR)view_wait_fatal=true;
 else if(expected==-EHOSTDOWN && !timed)test_session->blocked=true;
 else if(expected==-EHOSTDOWN)test_session->transport_failed=true;
 assert(xq_run(&response)==expected && xq_granted(response) && xq_calls==1 && !xq_blocks);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && xq_granted(xq_ticket.response));
 if(expected==-ETIMEDOUT){
  assert(jiffies-start>=30*HZ);
  assert(strstr(last_warning,"VIEW_ACQUIRE GRANTED at fence 6: view did not settle before the exchange deadline (-ETIMEDOUT)"));
 } else if(expected==-EHOSTDOWN)assert(!view_wait_sleeps);
 xq_teardown(response);
}
static void xq_grant_stops(void)
{
 xq_stop_case(-ETIMEDOUT,true);
 xq_stop_case(-EINTR,false);
 xq_stop_case(-EHOSTDOWN,false); // blocked session: a refused view
 xq_stop_case(-EHOSTDOWN,true);  // failed transport: the poll halt
}
/* 5f4: a session stop set while the settle wait is parked wakes it at once
 * (session->stop_wait, which hfs_view_reopen_wait watches through
 * hfs_view_watch_stops) instead of at the exchange's 30 s deadline.
 * view_wait_wakes makes a sleep that nothing woke run to its timeout, as in
 * the kernel. The block comes from another path of the mount, during the
 * first sleep: the actual hfs_session_block (actual_hfs_session_block), or
 * a failed transport's hfs_session_stop_wake. A silent write of blocked (no
 * wake-up, the pre-5f4 state of every writer) shows what the model catches:
 * that wait sleeps to the deadline. Either way the GRANTED is handed out
 * with -EHOSTDOWN, unblocked by the exchange, and the watch entry is gone.
 */
static void xq_block_hook(void)
{ if(view_wait_sleeps==1)actual_hfs_session_block(test_session,"test block","READ",-EIO); }
static void xq_silent_block_hook(void)
{ if(view_wait_sleeps==1)test_session->blocked=true; }
static void xq_transport_hook(void)
{ if(view_wait_sleeps==1){test_session->transport_failed=true;hfs_session_stop_wake(test_session);} }
static void xq_stop_wake_case(void (*hook)(void),bool woken)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;unsigned long start=jiffies;
 xq_setup("VIEW_ACQUIRE",true,steps,1,5);view_wait_hook=hook;view_wait_wakes=true;
 assert(xq_run(&response)==-EHOSTDOWN && xq_granted(response) && xq_calls==1 && !xq_blocks);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && view_wait_sleeps==1 && !view_wait_nr_watched);
 if(woken)assert(jiffies-start==10);
 else assert(jiffies-start==30*HZ);
 if(hook==xq_block_hook)assert(strstr(last_warning,"blocked by test block on READ (-5)") && test_session->block_reported==1);
 view_wait_wakes=false;test_session->block_reported=0;xq_teardown(response);
}
/* 5f4: the other two view waits that stop on a refused view watch
 * session->stop_wait too: a parked hfs_view_enter_until (RECALLING view)
 * returns -ESTALE, and hfs_view_retire_wait returns 0 for its caller to
 * check the stop, both after the one sleep the block ended.
 */
static void xq_stop_wake_others(void)
{
 struct hfs_view *view=test_session->view;void *cookie=NULL;unsigned long start;
 test_session->bridge_minor=4;view_wait_wakes=true;view_wait_step=10;
 view->phase=HFS_VIEW_RECALLING;view_wait_sleeps=0;view_wait_hook=xq_block_hook;start=jiffies;
 assert(hfs_view_enter_until(view,NULL,true,jiffies+30*HZ,&cookie)==-ESTALE && !cookie);
 assert(jiffies-start==10 && view_wait_sleeps==1 && !view_wait_nr_watched);
 test_session->blocked=false;test_session->block_reported=0;view->phase=HFS_VIEW_LIVE;
 view_wait_sleeps=0;start=jiffies;
 assert(!hfs_view_retire_wait(view,atomic_long_read(&view->retirement_releases),
                              view->retire_progress,jiffies+30*HZ));
 assert(jiffies-start==10 && view_wait_sleeps==1 && !view_wait_nr_watched && test_session->blocked);
 test_session->blocked=false;test_session->block_reported=0;test_session->bridge_minor=0;
 view_wait_wakes=false;view_wait_step=0;view_wait_hook=NULL;
}
static void xq_stop_wakes(void)
{
 xq_stop_wake_case(xq_block_hook,true);
 xq_stop_wake_case(xq_transport_hook,true);
 xq_stop_wake_case(xq_silent_block_hook,false);
 xq_stop_wake_others();
}
/* 2f4 review 1: an unadopted lease (handed out only for release) is no
 * authority: no initial bind and no page lease take it.
 */
static void xq_unadopted_refused(void)
{
 struct hfs_view *view=test_session->view;struct hfs_view_stamp stamp;struct hfs_cache_page *entry;
 static struct hfs_view_ticket credit={.control=true};
 struct hfs_lease lease={0};
 assert(!hfs_json_parse("{\"target\":{}}",13,&lease.json));
 kref_init(&lease.refs);lease.release_ticket=&credit;lease.unadopted=true;lease.visibility=generation;
 memcpy(lease.target_hash,view->target_hash,32);
 assert(hfs_view_bind_initial(view,&lease)==-ESTALE);
 assert(!hfs_view_snapshot(view,&stamp) && !hfs_view_page_prepare(view,&stamp,&entry));
 assert(hfs_view_page_lease(entry,&lease)==-ESTALE && !entry->lease);
 lease.unadopted=false;assert(!hfs_view_page_lease(entry,&lease) && entry->lease==&lease);
 entry->lease=NULL;hfs_view_page_put(entry);hfs_json_free(lease.json);
}
/* Fail closed as before 2f4: an unverified GRANTED (-EKEYREJECTED), one that
 * stays not current at a settled view after its re-query (-EPROTO), and a
 * DIRTY_RESERVE reservation that is not current (its source needs
 * QUIESCENT/STOPPED, so it never waits for LIVE) block the session at once.
 * A current DIRTY_RESERVE still passes.
 */
static void xq_fail_closed(void)
{
 static const struct xq_step lease[]={{"GRANTED","lease",6,NULL},{"GRANTED","lease",6,NULL}};
 static const struct xq_step dirty[]={{"GRANTED","reservation",1,NULL}};
 struct hfs_json *response=NULL;
 xq_setup("VIEW_ACQUIRE",true,lease,2,6);xq_unverified=true;
 assert(xq_run(&response)==-EKEYREJECTED && !response && xq_calls==1 && xq_blocks==1 && xq_block_err==-EKEYREJECTED);
 assert(xq_ticket.uncertain && !warnings);xq_teardown(NULL);
 xq_setup("VIEW_ACQUIRE",true,lease,2,6);xq_never_current=true;
 assert(xq_run(&response)==-EPROTO && xq_calls==2 && !view_wait_sleeps && xq_blocks==1 && xq_ticket.uncertain);
 xq_teardown(NULL);
 xq_setup("DIRTY_RESERVE",true,dirty,1,6);
 assert(xq_run(&response)==-ESTALE && !response && xq_calls==1 && xq_blocks==1 && xq_block_err==-ESTALE);
 assert(!view_wait_sleeps && !warnings && xq_ticket.uncertain);xq_teardown(NULL);
 xq_setup("DIRTY_RESERVE",true,dirty,1,6);test_session->view->phase=HFS_VIEW_QUIESCENT;
 assert(!xq_run(&response) && response && xq_calls==1 && !xq_blocks && xq_ticket.terminal);
 xq_teardown(response);
}
/* xf4: an advance ticket's GRANTED on another target than its expected one
 * is never current at receipt; the exchange hands it out at once (0, no
 * settle wait, no re-query, no block) for hfs_lease_decode to classify.
 * Pre-xf4 the same reply settled, re-queried and blocked (-EPROTO).
 */
static void xq_advance_setup(const struct xq_step *steps,unsigned int nr,u64 fence,bool advance,const char *target)
{
 xq_setup("VIEW_ACQUIRE",true,steps,nr,fence);xq_ticket.advance=advance;xq_target=target;
 xq_ticket.payload.len=0;hfs_buf_literal(&xq_ticket.payload,"{\"target\":{\"t\":1}}");
}
static void xq_advance_moved(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL},{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;
 xq_advance_setup(steps,2,6,true,"{\"t\":2}");xq_never_current=true;
 assert(!xq_run(&response) && xq_granted(response) && xq_calls==1 && xq_source_calls==1);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && !xq_blocks && !test_session->blocked);
 assert(!view_wait_sleeps && !warnings);
 xq_teardown(response);
}
/* An advance ticket granted its own expected target, not current yet (the
 * mount's fence is behind): no advance at all, it settles as in 2f4.
 */
static void xq_advance_same_target(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL},{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;
 xq_advance_setup(steps,2,5,true,"{\"t\":1}");xq_acks_at=2;xq_acked_fence=6;
 assert(!xq_run(&response) && xq_granted(response) && xq_calls==2 && view_wait_sleeps==2 && !xq_blocks);
 assert(strstr(last_warning,"is not current (mount fence 5, view LIVE); querying again once the view settles"));
 xq_teardown(response);
}
/* 4h4 review round 1: when the expected target of the ticket cannot be read
 * (here an unparseable bound payload; in the kernel a failed allocation) the
 * moved grant is handed out with -EXDEV, so hfs_lease_acquire_ex builds it
 * unadopted and the caller releases it: no settle, no block, no leaked host
 * lease. Pre-review the reply was taken as moved and returned as 0.
 */
static void xq_advance_unreadable(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;
 xq_advance_setup(steps,1,6,true,"{\"t\":2}");xq_never_current=true;
 xq_ticket.payload.len=0;hfs_buf_literal(&xq_ticket.payload,"{\"target\":");
 assert(xq_run(&response)==-EXDEV && xq_granted(response) && xq_calls==1 && !view_wait_sleeps);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && !xq_blocks && !test_session->blocked);
 xq_teardown(response);
}
/* ch4 (4h4 round-2 review): the same unreadable expected target through
 * the actual hfs_lease_acquire_ex (actual_hfs_lease_acquire_ex). Fixtures:
 * the ticket it prepares is xq_ticket, fresh and unbound (the actual
 * exchange binds the actual payload); the host's reply is a full GRANTED
 * lease on another target; after the bind, the step hook truncates the
 * bound payload (in the kernel hfs_view_grant_moved's parse fails on
 * memory). gn4: the control release ticket it prepares before the
 * VIEW_ACQUIRE is xq_release_credit; hfs_lease_own checks it receives that
 * ticket and takes it over, as the kernel's does. Expected: -EXDEV with the
 * lease decoded and built unadopted (no candidate, no provider check), owned
 * for release, holding the terminal ticket; no settle, no block.
 */
static unsigned int xq_owns;
static struct hfs_view_ticket xq_release_credit={.control=true};
static int hfs_lease_own(const struct hfs_cred *cred,const struct hfs_cap *description,
                         struct hfs_view_ticket **release,struct hfs_lease *lease)
{
 assert(cred && !description && *release==&xq_release_credit);
 xq_owns++;lease->release_ticket=*release;*release=NULL;return 0;
}
int hfs_view_ticket_prepare(struct hfs_session *session,const struct hfs_cred *cred,bool control,
                            struct hfs_view_ticket **ticket)
{ assert(session==test_session && cred);*ticket=control?&xq_release_credit:&xq_ticket;return 0; }
int hfs_view_ticket_activate(struct hfs_view_ticket *ticket) { assert(ticket==&xq_ticket);return 0; }
static void xq_unbind_ticket(void)
{
 static struct hfs_token scratch[4096];
 xq_ticket.bound=xq_ticket.admitted=false;xq_ticket.operation[0]=0;xq_ticket.scratch=scratch;
 hfs_buf_free(&xq_ticket.payload);
 assert(!hfs_buf_init(&xq_ticket.payload,4096) && !hfs_buf_init(&xq_ticket.original,4096));
 assert(!hfs_buf_init(&xq_ticket.request,64));hfs_buf_literal(&xq_ticket.request,"{\"r\":7}");
}
static void xq_truncate_payload(struct hfs_view *view)
{ assert(xq_ticket.bound && xq_ticket.payload.len>10);xq_ticket.payload.len=10; }
static void xq_advance_unreadable_acquire(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,xq_truncate_payload}};
 static const char domain[]="{\"domain\":1}";
 struct hfs_buf expected={0};struct hfs_lease *lease=NULL;bool blocked=true;u8 hash[32];
 unsigned int verifies=advance_verifies;int err;
 xq_advance_setup(steps,1,6,true,"{\"t\":2}");xq_never_current=true;xq_unbind_ticket();
 assert(!hfs_json_parse(domain,strlen(domain),&xq_domain_json));xq_domain.json=xq_domain_json;
 test_session->domain=&xq_domain;xq_full_lease=true;xq_owns=0;
 memcpy(test_session->enrollment.context,xq_scope,strlen(xq_scope));test_session->enrollment.context_len=strlen(xq_scope);
 assert(!hfs_buf_init(&expected,64));hfs_buf_literal(&expected,"{\"t\":1}");
 err=actual_hfs_lease_acquire_ex(test_session,(const struct hfs_cred *)(void *)&xq_owns,NULL,NULL,0,false,
                                 &expected,true,&lease,&blocked);
 assert(err==-EXDEV && lease && !blocked && xq_calls==1 && !view_wait_sleeps && xq_owns==1);
 assert(lease->unadopted && !lease->advance && uuid_is_null(&lease->visibility) && advance_verifies==verifies);
 hfs_hash((const u8 *)"{\"t\":2}",7,hash);
 assert(!memcmp(lease->target_hash,hash,32) && lease->fence==6 && lease->revision==1);
 assert(lease->ticket==&xq_ticket && lease->release_ticket==&xq_release_credit);
 assert(xq_ticket.terminal && !xq_ticket.uncertain && xq_ticket.advance && !xq_blocks && !test_session->blocked);
 hfs_json_free(lease->json);free(lease);hfs_buf_free(&expected);
 hfs_buf_free(&xq_ticket.request);hfs_buf_free(&xq_ticket.original);
 hfs_json_free(xq_domain_json);test_session->domain=NULL;xq_full_lease=false;
 test_session->enrollment.context_len=0;
 xq_teardown(NULL);
}
/* Without advance a moved target still fails closed: settle, re-query,
 * -EPROTO and the session blocked, as before xf4.
 */
static void xq_no_advance_moved(void)
{
 static const struct xq_step steps[]={{"GRANTED","lease",6,NULL},{"GRANTED","lease",6,NULL}};
 struct hfs_json *response=NULL;
 xq_advance_setup(steps,2,6,false,"{\"t\":2}");xq_never_current=true;
 assert(xq_run(&response)==-EPROTO && xq_calls==2 && xq_blocks==1 && xq_ticket.uncertain);
 xq_teardown(NULL);
}
/* xf4: the actual hfs_lease_decode_target classification of a GRANTED lease
 * target (advance_json: {"t":3}) against the request's expected target.
 */
static int decode_case(bool advance,const char *expected,bool unadopted,struct hfs_lease *lease)
{
 struct hfs_view_ticket ticket={.advance=advance};struct hfs_buf buf={0};int err;
 memset(lease,0,sizeof(*lease));
 if(expected){assert(!hfs_buf_init(&buf,64));hfs_buf_literal(&buf,expected);}
 err=hfs_lease_decode_target(test_session,&ticket,advance_json,hfs_json_field(advance_json,0,"target"),
                             expected ? &buf : NULL,unadopted,lease);
 hfs_buf_free(&buf);return err;
}
static void decode_checks(void)
{
 struct hfs_view *view=test_session->view;struct hfs_lease lease,adopted;
 struct hfs_view_stamp stamp;struct hfs_buf target={0};u64 before;
 assert(view->phase==HFS_VIEW_LIVE && view->target.len==2 && view->nr_mappings==1 && !view->nr_mmapped);
 // An advance candidate is never published before its adoption, even at
 // the view's current stamp and target hash.
 struct hfs_observation unadopted={.view=view,.lease=&lease};
 memset(&lease,0,sizeof(lease));lease.advance=true;memcpy(lease.target_hash,view->target_hash,32);
 INIT_LIST_HEAD(&unadopted.list);assert(!hfs_view_snapshot(view,&unadopted.stamp));
 assert(hfs_mmap_publish(view,&unadopted)==-EXDEV && !view->nr_observations && !lease.published);
 lease.advance=false;assert(!hfs_mmap_publish(view,&unadopted) && view->nr_observations==1); // the control
 list_del_init(&unadopted.list);view->nr_observations--;
 advance_supported=true;advance_capture=view->revision;advance_verifies=0;advance_verify_err=0;
 // A mismatched target without advance is still refused (blocks, -ESTALE).
 assert(decode_case(false,"{}",false,&lease)==-ESTALE && !lease.advance && !lease.unadopted);
 // The candidate: the view still holds the expected target at the capture.
 assert(!decode_case(true,"{}",false,&lease) && lease.advance && !lease.unadopted && lease.target_hash[0]==3);
 assert(advance_verifies==1);
 // Its adoption, then a replay of the same reply for the same request
 // (expected {}): the view now holds {"t":3} and the replay is current for
 // it, so it is accepted as an ordinary lease, no candidate. A re-captured
 // expectation ({"t":3}) is an ordinary grant as well.
 adopted=lease;adopted.json=advance_json;
 assert(!hfs_buf_init(&target,HFS_TARGET_MAX) && !hfs_view_capture_ex(view,&stamp,&target,NULL));
 before=view->revision;
 assert(!hfs_view_advance(view,&adopted,&stamp,&target,jiffies+1000) && view->revision==before+1);
 advance_capture=view->revision; // the replay's receipt
 assert(!decode_case(true,"{}",false,&lease) && !lease.advance && !lease.unadopted && advance_verifies==3);
 assert(lease.target_hash[0]==3);
 assert(!decode_case(true,"{\"t\":3}",false,&lease) && !lease.advance && !lease.unadopted && advance_verifies==3);
 // The expected target itself, or none: verified as before (hfs_view_target).
 assert(!decode_case(false,"{\"t\":3}",false,&lease) && !lease.unadopted && lease.target_hash[0]==3);
 assert(!decode_case(false,NULL,false,&lease) && !lease.unadopted);
 // A replay after a further move (a recall back to the first target): no
 // candidate (its receipt predates the move) and not current: built
 // unadopted (-EXDEV upstream), never -ESTALE (no block).
 same_target_recall(view);
 assert(!decode_case(true,"{}",false,&lease) && lease.unadopted && !lease.advance && advance_verifies==4);
 // A settle stop's unadopted grant stays unadopted, moved or not.
 assert(!decode_case(true,"{}",true,&lease) && lease.unadopted && advance_verifies==4);
 // A refused native check, or no provider support: unadopted.
 advance_capture=view->revision;advance_verify_err=-EKEYREJECTED;
 assert(!decode_case(true,"{}",false,&lease) && lease.unadopted);
 advance_verify_err=0;
 hfs_buf_free(&target);advance_supported=false;
 assert(!view->target_hash[0]);
}
static void grant_settle_checks(void)
{
 struct hfs_view *view=test_session->view;
 assert(view->phase==HFS_VIEW_LIVE && !view->active);
 xq_grant_before_fence();
 xq_grant_old_revision();
 xq_grant_passed();
 xq_grant_stops();
 xq_stop_wakes();
 xq_fail_closed();
 xq_unadopted_refused();
 xq_advance_moved();
 xq_advance_same_target();
 xq_advance_unreadable();
 xq_advance_unreadable_acquire();
 xq_no_advance_moved();
}
/* er4: the actual poll worker and event executor loop (poll.c). */
#include "poll.c"
int main(void)
{
 struct hfs_provider provider={reserve,unreserve,provider_leave,NULL};struct hfs_session session={.provider=&provider};
 struct address_space mapping={.id=1,.a_ops=&hfs_cache_aops};struct hfs_inode inode={.inode={&mapping,1}};
 struct hfs_cap cap={.token={1}};struct hfs_description desc={.cap=&cap};struct file file={&inode.inode,&desc};struct vm_area_struct vma={&file};
 test_vma=&vma;test_session=&session;test_inode=&inode;mutex_init(&session.lock);mutex_init(&session.retirement);INIT_LIST_HEAD(&inode.view_list);
 assert(!hfs_view_new(&session,&generation));observed_view=session.view;assert(!hfs_view_register_inode(&inode.inode));
 assert(!hfs_json_parse("{\"target\":{}}",13,&target_event));
 assert(!hfs_json_parse("{\"target\":{\"t\":2}}",18,&other_target_event)); // 1h4
 assert(!hfs_json_parse("{\"target\":{\"t\":3}}",18,&advance_json)); // xf4
 assert(!hfs_json_parse("{\"target\":{\"t\":3}}",18,&advance_event));
 // p84 (zq3-r9 R9-1): an in-flight request's published DOMAIN observation
 // lease is never a pressure victim. With no cache lease pressure is a no-op;
 // only hfs_mmap_end's cleanup releases it once the request has ended.
 // Of the p84 observation-lease checks only this first assertion fails on the
 // pre-p84 source; the later ones pin the recall semantics around it.
 static struct hfs_lease observed_lease;static struct hfs_view_ticket observed_credit={.control=true};
 struct hfs_observation observation={.view=session.view,.lease=&observed_lease};
 kref_init(&observed_lease.refs);observed_lease.release_ticket=&observed_credit;observed_lease.published=true;
 INIT_LIST_HEAD(&observation.list);list_add_tail(&observation.list,&session.view->observations);session.view->nr_observations++;
 assert(hfs_mmap_pressure(session.view,false)==-EAGAIN && !releases && !observed_lease.released && !observed_lease.revoked);
 for(unsigned int i=0;i<128;i++)clean_page(session.view,&mapping,i);
 assert(session.view->nr_cached==128);struct hfs_view_stamp old_stamp;struct hfs_cache_page *extra=NULL;
 // p84 review: a transport-triggered (background) pass releases no cache
 // lease either while that observation is in flight; it would recall the
 // domain under the request. This fails on the first p84 commit. The hold
 // is bounded: it still holds one jiffy before HFS_PRESSURE_HOLD_MS.
 jiffies=1000;
 assert(hfs_mmap_pressure(session.view,true)==-EAGAIN && !releases && session.view->nr_cached==128 && !observed_lease.revoked);
 assert(session.view->pressure_holding && session.view->pressure_held_since==1000);
 jiffies=1000+msecs_to_jiffies(HFS_PRESSURE_HOLD_MS)-1;
 assert(hfs_mmap_pressure(session.view,true)==-EAGAIN && !releases && session.view->nr_cached==128);
 // A capacity caller (129th page ENOSPC) ignores the hold and releases now.
 assert(!hfs_view_snapshot(session.view,&old_stamp));assert(hfs_view_page_prepare(session.view,&old_stamp,&extra)==-ENOSPC && !extra);
 assert(hfs_mmap_fault_error(session.view,-ENOSPC)==VM_FAULT_NOPAGE);
 assert(releases==1 && session.view->phase==HFS_VIEW_LIVE && !session.view->nr_cached && session.view->revision>old_stamp.revision);
 // Pressure released a cache lease. The recall it started still stopped the
 // view and revoked the in-flight observation without waiting for it or
 // releasing it: STOP never depends on an observation's request ending.
 assert(last_release!=&observed_lease && !observed_lease.released && observed_lease.revoked);
 assert(!hfs_view_snapshot(session.view,&old_stamp));assert(!hfs_view_page_prepare(session.view,&old_stamp,&extra));hfs_view_page_put(extra);
 // p84 round 2: past the bound the held background pass releases one cache
 // lease although the observation is still in flight (host acquisition
 // capacity may depend on it), never the observation lease, and restarts.
 jiffies=1000+msecs_to_jiffies(HFS_PRESSURE_HOLD_MS);clean_page(session.view,&mapping,0);
 assert(!hfs_mmap_pressure(session.view,true) && releases==2 && last_release==&leases[0] && !session.view->nr_cached);
 assert(!session.view->pressure_holding && !observed_lease.released);
 // Read-first page_mkwrite uses the exact original page, unlocks before its
 // funded RELEASE, and retries only after actual stopped cache invalidation.
 // The observation is still in flight, so a background flag on mkwrite would
 // hold here and fail.
 clean_page(session.view,&mapping,0);struct vm_fault vmf={&vma,&folios[0].page};struct page *original=vmf.page;
 assert(hfs_mmap_mkwrite(&vmf)==VM_FAULT_NOPAGE && vmf.page==original);
 assert(releases==3 && session.view->phase==HFS_VIEW_LIVE && !session.view->nr_cached && !folios[0].page.private);
 list_del(&observation.list);session.view->nr_observations--;
 // With no observation in flight the background pass keeps its purpose and
 // releases a published cache lease at once, starting the same recall.
 clean_page(session.view,&mapping,0);
 assert(!hfs_mmap_pressure(session.view,true) && releases==4 && last_release==&leases[0] && !session.view->nr_cached);
 // ie4: hfs_mmap_begin's re-check retry and hfs_attr_restamp, on this
 // LIVE view with no cache page and no observation in flight.
 observation_retry_checks(&session);
 // 2f4: the actual hfs_view_exchange on a verified GRANTED that is not current.
 grant_settle_checks();
 // xf4: the actual decode classification of an advance grant (cacheless
 // view; tj4: with the never-mmapped inode still registered).
 decode_checks();
 // A source verifier refusal cannot manufacture DRAINED or reopen.
 clean_page(session.view,&mapping,0);invalid_source=1;
 assert(hfs_mmap_mkwrite(&vmf)==VM_FAULT_SIGBUS && session.view->phase==HFS_VIEW_STOPPED);
 assert(releases==5 && session.view->nr_cached==1);invalid_source=0;
 // Explicit fixture teardown of the denied stopped cache, not authority proof.
 assert(!invalidate_inode_pages2(&mapping));
 // Actual drain result validation and actual DRAINED registry gate: short and
 // error results retain the immutable obligation and can never close it.
 struct hfs_request request={.terminal=true};struct hfs_cache_page entry={0};
 struct hfs_dirty dirty={.adopted=true,.frozen=true,.request=&request,.entry=&entry,.length=4};
 INIT_LIST_HEAD(&dirty.list);list_add_tail(&dirty.list,&session.view->dirty);session.view->nr_dirty=1;
 session.view->phase=HFS_VIEW_INSTALLED_DRAIN;
 assert(!hfs_json_parse("{\"code\":\"OK\",\"count\":3}",strlen("{\"code\":\"OK\",\"count\":3}"),&request.result));
 assert(hfs_dirty_drain(session.view,&dirty)==-EIO && mapping_error==-EIO && !dirty.resolved);
 assert(hfs_mmap_finish_drained(session.view)==-EBUSY && session.view->phase==HFS_VIEW_INSTALLED_DRAIN);
 hfs_json_free(request.result);assert(!hfs_json_parse("{\"code\":\"IO\"}",13,&request.result));
 assert(hfs_dirty_drain(session.view,&dirty)==-EIO && !dirty.resolved);
 assert(hfs_mmap_finish_drained(session.view)==-EBUSY && session.view->phase!=HFS_VIEW_DRAINED);
 hfs_json_free(request.result);list_del_init(&dirty.list);session.view->nr_dirty=0;
 // 1a4: a fault parked behind a recall that never finishes gets SIGBUS once
 // hfs_view_enter times out; retrying it would restore the unbounded wait.
 assert(hfs_mmap_fault_error(session.view,-ETIMEDOUT)==VM_FAULT_SIGBUS);
 // 1a4 review (pre-existing): a refusal no retry can cure gets SIGBUS, not
 // NOPAGE. Before, a fault on a fenced view retried forever, and a kernel
 // uaccess fault could not even be killed. A transient one still retries.
 assert(hfs_mmap_fault_error(session.view,-ESTALE)==VM_FAULT_NOPAGE);
 assert(hfs_mmap_fault_error(session.view,-EAGAIN)==VM_FAULT_NOPAGE);
 test_fatal_signal=true;
 assert(hfs_mmap_fault_error(session.view,-ERESTARTSYS)==VM_FAULT_SIGBUS);
 assert(hfs_mmap_fault_error(session.view,-ESTALE)==VM_FAULT_SIGBUS);
 test_fatal_signal=false;
 session.blocked=true;assert(hfs_mmap_fault_error(session.view,-ESTALE)==VM_FAULT_SIGBUS);session.blocked=false;
 session.closing=true;assert(hfs_mmap_fault_error(session.view,-EAGAIN)==VM_FAULT_SIGBUS);session.closing=false;
 {
  enum hfs_view_phase phase=session.view->phase;int before=releases;
  session.view->phase=HFS_VIEW_FENCED;
  assert(hfs_mmap_fault_error(session.view,-ESTALE)==VM_FAULT_SIGBUS);
  assert(hfs_mmap_fault_error(session.view,-ENOSPC)==VM_FAULT_SIGBUS && releases==before);
  session.view->phase=phase;
 }
 view_worker_log_checks(&session);
 poll_worker_checks();
 hfs_json_free(target_event);hfs_json_free(other_target_event);hfs_json_free(advance_json);hfs_json_free(advance_event);hfs_view_unregister_inode(&inode.inode);hfs_view_fence(session.view);assert(!hfs_view_free(&session));
 assert(!reservations && !module_refs);
 puts("PASS: actual128-clean pressure/129th admission,mkwrite release/stop/install/reopen,in-flight observation lease never released,background pass held (bounded) while observing,observation re-check retry (recall before/after grant re-acquires,no release recall,no self-recall loop,moved target,refusals,deadline,no leak,RETIRED_ID passed through,host BLOCKED retried only after retirement progress (held lease released first,at most 3 retries,ticket budget kept),progress by the cleanup worker during the pause or after a busy try,1h4 BLOCKED after a reinstall re-checked at once (2 tickets),busy retirement waited for not counted (5 busy rounds granted,never ending -EAGAIN at the deadline,capacity BLOCKED still needs progress,release count after the unlock,request-retirement holder wakes the waiter,wait slice bounds an unknown holder,a round that ran -EBUSY counted,stops checked after a wake),no progress/deadline -EAGAIN at once,BLOCKED retire re-sent after recall/next observation (rate-limited),attr re-stamp/re-issue,moved LOOKUP FORGET balanced,2f4 passed grant re-acquired),2f4 exchange: GRANTED before the fence raise re-queried after the REOPENED ACK,old revision re-queried at once,passed by a later recall -EXDEV,deadline/signal/block/transport stops hand the GRANTED out without a block,5f4 a block or failed transport wakes the settle wait (and enter/retire waits) at once instead of at the deadline,unadopted lease never bound or page-leased,unverified/never-current/DIRTY fail closed,xf4 advance (cacheless view requests and adopts in one acquisition,mapped/paged/unsupported view never requests,readmitted grant after a reinstall unadopted -EXDEV then advance again and adopted (3q4),refusal after a STOP before any install (view left LIVE) then advance again and adopted (5q4),unmoved LIVE refusal then no advance,current moved grant accepted but held,moved advance grant handed out without settle,unreadable expected target -EXDEV unadopted through hfs_lease_acquire_ex,moved target without advance still blocks,decode classification incl. replay after adoption and after a further move),source denial,short/error neverDRAINED,er4 actual poll worker (EMPTY re-polled after 10 ms for the same after_sequence,missed/delayed EMPTY no delivery,each valid EVENT taken once,after_sequence moved only by an accepted EVENT,gap accepted,malformed EMPTY/duplicate/older/wrong session/channel/kind/minor/domain/cell/sequence 0/null recall/verifier refusal/transport error stop the worker with nothing more sent,wrong recall stopped by the executor,bu4 -EAGAIN refused before sending retried after 10 ms (worker survives,at most 3000 retries in a row then stopped,count restarted by a reply,never while the session is blocked or stopping,other errnos stop at once),full queue waits for the executor,executor retry,executor and fence races,shutdown); primitive VFS/PTE/source boundaries only");return 0;
}
