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
}

static void et4_regressions(struct fixture_session *f) {
 bool passed=regression_child("et4-units",et4_unit_regression,f);
 assert(passed);
 fprintf(stderr,"PASS: et4 units: exact charge and exactly-once put, 5-slot package close cases and sixth-child refusal (T13), closed cleanup results (D8), admission matrix, grant refusals by lane kind and window (T2), put sites P1 P6 P7 P8 P11\n");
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
    if(!err)assert(!process->exit_unit);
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
 return false;
}
