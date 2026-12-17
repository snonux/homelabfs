// SPDX-License-Identifier: GPL-2.0-only
/* er4: the actual guest poll worker. hfs_mmap_poll sends the guest's
 * VIEW_WAIT (the backend maps it to native VIEW_POLL) with after_sequence,
 * checks the reply with the actual hfs_mmap_event_check and queues an
 * accepted EVENT for the actual event executor loop (hfs_mmap_events).
 * Fixtures: hfs_control (a script of host replies, each one exchange, with
 * the transport metadata the real transport sets), the provider's native
 * view_event verifier, hfs_mmap_process (it records the events it takes and
 * models only one rule of the real one: a RECALL for another recall than
 * the one in progress is refused -ESTALE) and the two workqueues (pt_queue:
 * queued flags, the delay kept; pt_run runs the works one at a time, the
 * executor first). Concurrency is modelled by hooks that run while an
 * exchange is in flight; this is no proof of kernel scheduling.
 *
 * The worker's rules pinned here:
 * - after EMPTY it polls again (with a 10 ms back-off, never a spin) and
 *   asks after the same sequence: EMPTY, also a missed one, is no delivery;
 * - an EVENT is accepted only if it is a well-formed recall-channel frame
 *   of this session and minor, for this domain, verified by the provider,
 *   and newer than after_sequence; only then does after_sequence advance;
 *   gaps are accepted (host sequences are per controller, not per domain);
 * - each accepted EVENT is taken by the executor exactly once;
 * - every refused reply and every transport error stops the worker for
 *   good (hfs_mmap_fail): no further VIEW_WAIT, the reply kept;
 * - bu4: the one exception is hfs_control's -EAGAIN while the session is
 *   not blocked (refused before sending: no free reserved cell). The worker
 *   polls again 10 ms later, at most HFS_POLL_BUSY_RETRIES_MAX times in a
 *   row; one more refusal stops it for good. A blocked session, or any
 *   other errno, is never retried;
 * - stopping ends polling without delivering anything new.
 *
 * The fixture hfs_control fails in the two ways the real one does:
 * - PT_ERROR, an uncertain exchange: the command was sent, and the session
 *   is blocked before the errno returns (hfs_control_request's fault path);
 * - PT_REFUSED, a refusal before sending: nothing is sent, so no
 *   after_sequence is recorded, and the session is left as it was.
 */
#define PT_MAX 32U
enum pt_kind { PT_EMPTY, PT_EVENT, PT_ERROR, PT_RAW, PT_REFUSED };
/* Faults on an EVENT frame or body (all refused by hfs_mmap_event_check). */
enum {
 PT_SESSION=1,PT_CHANNEL=2,PT_KIND=4,PT_MINOR=8,PT_UNTRANSPORTED=16,PT_CELL=32,PT_DOMAIN=64,
};
struct pt_step {
 enum pt_kind kind;
 u64 sequence;         /* EVENT */
 unsigned char recall; /* EVENT: first byte of its recall UUID, 0 the null UUID */
 unsigned int fault;   /* EVENT: PT_* */
 int err;              /* ERROR, REFUSED: hfs_control's errno */
 const char *raw;      /* RAW: the reply's payload object */
 void (*hook)(void);   /* runs while this exchange is in flight */
 unsigned long delay;  /* jiffies the exchange takes (a delayed reply) */
 unsigned int times;   /* calls this step answers (0: one) */
};
#define PT_EV(seq,rec) {.kind=PT_EVENT,.sequence=(seq),.recall=(rec)}
#define PT_NONE {.kind=PT_EMPTY}
/* bu4: n calls in a row refused -EAGAIN before sending (no free reserved cell). */
#define PT_BUSY(n) {.kind=PT_REFUSED,.err=-EAGAIN,.times=(n)}
#define PT_LIST(...) ((const u64[]){__VA_ARGS__}),(unsigned int)(sizeof((const u64[]){__VA_ARGS__})/sizeof(u64))
static const char pt_domain_text[]="{\"kind\":\"DOMAIN\",\"scope\":7}";
static const char pt_other_domain[]="{\"kind\":\"DOMAIN\",\"scope\":8}";
static const uuid_t pt_sid={{0x5e,0x55,[15]=1}};
static struct hfs_cap pt_domain;
static struct hfs_session *pt_saved;
static struct hfs_mmap_control *pt_ctl; /* NULL outside a poll case */
static struct {
 struct hfs_provider provider;struct hfs_session session;struct hfs_mmap_control control;
 const struct pt_step *steps;unsigned int nr_steps,step;
 unsigned int repeat;  /* calls the current step has answered */
 unsigned int refused; /* calls refused before sending (PT_REFUSED) */
 u64 after[PT_MAX];unsigned int sent;
 bool poll_pending,events_pending,quiet;unsigned long poll_delay;
 u64 taken[PT_MAX];unsigned int nr_taken,process_calls;
 int process_err[PT_MAX]; /* by process call: its refusal, 0 to take it */
 unsigned char recall;    /* the recall in progress (process model) */
 int verify_err;unsigned int verify_calls;
 u64 cell;
} pt;
static int pt_queue(struct delayed_work *work,unsigned long delay)
{
 if(!pt_ctl)return -1;
 if(work==&pt_ctl->poll){if(pt.poll_pending)return 0;pt.poll_pending=true;pt.poll_delay=delay;return 1;}
 if(work==&pt_ctl->events){if(pt.events_pending)return 0;pt.events_pending=true;return 1;}
 return -1;
}
static int pt_verify(struct hfs_session *session,const struct hfs_json *json,int token)
{
 assert(session==&pt.session && token==hfs_json_field(json,hfs_json_field(json,0,"payload"),"event"));
 pt.verify_calls++;return pt.verify_err;
}
static int hfs_mmap_process(struct hfs_mmap_control *control,struct hfs_json *json)
{
 int event=hfs_json_field(json,hfs_json_field(json,0,"payload"),"event"),err;
 u64 sequence;uuid_t id;
 assert(control==pt_ctl && pt.process_calls<PT_MAX);
 err=pt.process_err[pt.process_calls++];
 if(err)return err;
 assert(!hfs_json_u64(json,hfs_json_field(json,event,"sequence"),&sequence));
 assert(!hfs_uuid(json,hfs_json_field(json,event,"recall"),&id));
 if(pt.recall && pt.recall!=id.b[0])return -ESTALE;
 pt.recall=id.b[0];
 assert(pt.nr_taken<PT_MAX);pt.taken[pt.nr_taken++]=sequence;
 return 0;
}
/* The reply body of step s, in canonical key order. */
static void pt_body(char *out,size_t size,const struct pt_step *s)
{
 static const char hash[]="abababababababababababababababababababababababababababababababab";
 if(s->kind==PT_RAW){assert(snprintf(out,size,"%s",s->raw)<(int)size);return;}
 if(s->kind==PT_EMPTY){assert(snprintf(out,size,"{\"event\":null,\"status\":\"EMPTY\"}")<(int)size);return;}
 assert(snprintf(out,size,"{\"event\":{\"authority_hash\":\"%s\",\"closure_hash\":\"%s\",\"domain\":%s,"
  "\"inventory_hash\":\"%s\",\"manifest_hash\":null,\"old_visibility\":\"0f000000-0000-0000-0000-000000000001\","
  "\"phase\":\"RECALL\",\"recall\":\"%02x000000-0000-0000-0000-000000000000\",\"sequence\":%llu,\"target\":null},"
  "\"status\":\"EVENT\"}",hash,hash,s->fault&PT_DOMAIN?pt_other_domain:pt_domain_text,hash,s->recall,
  (unsigned long long)s->sequence)<(int)size);
}
/* The transport metadata of an accepted frame (hfs_control's checks), with
 * the step's faults.
 */
static void pt_frame(struct hfs_json *json,unsigned int fault)
{
 json->transported=!(fault&PT_UNTRANSPORTED);
 json->channel=fault&PT_CHANNEL?HFS_CHANNEL_RESULT:HFS_CHANNEL_RECALL;
 json->frame_kind=fault&PT_KIND?HFS_FRAME_RESULT:HFS_FRAME_RECALL;
 json->frame_minor=fault&PT_MINOR?3:4;
 json->native_session=pt_sid;if(fault&PT_SESSION)json->native_session.b[15]^=1;
 json->native_cell=fault&PT_CELL?0:++pt.cell;
}
/* The worker's one transport call: one scripted exchange (a step with
 * times answers that many calls). Its payload must be exactly
 * {after_sequence,domain}; after_sequence is recorded from the bytes sent,
 * not from the worker's state. bu4: a PT_REFUSED call sends nothing, so it
 * records none and leaves the session as it was; a PT_ERROR call was sent
 * and blocks the session, as the real hfs_control does for an uncertain
 * exchange.
 */
int hfs_control(struct hfs_session *session,const char *operation,const struct hfs_buf *payload,
                bool reserved,struct hfs_json **out)
{
 char want[128],body[2048],text[2100];unsigned long long after;int n=0;
 const struct pt_step *s;
 assert(pt_ctl && !pt.quiet && session==&pt.session && !strcmp(operation,"VIEW_WAIT") && reserved);
 assert(payload==&pt_ctl->poll_payload && !payload->error && pt.step<pt.nr_steps && pt.sent<PT_MAX);
 s=&pt.steps[pt.step];
 if(++pt.repeat>=(s->times?s->times:1U)){pt.step++;pt.repeat=0;}
 assert(sscanf(payload->data,"{\"after_sequence\":%llu,%n",&after,&n)==1 && n>0);
 snprintf(want,sizeof(want),"\"domain\":%s}",pt_domain_text);
 assert(payload->len==(u32)n+strlen(want) && !memcmp(payload->data+n,want,strlen(want)));
 if(s->kind==PT_REFUSED){pt.refused++;if(s->hook)s->hook();return s->err;}
 pt.after[pt.sent++]=after;
 if(s->hook)s->hook();
 jiffies+=s->delay;
 if(s->kind==PT_ERROR){hfs_session_mark_blocked(session);return s->err;}
 pt_body(body,sizeof(body),s);
 snprintf(text,sizeof(text),"{\"payload\":%s}",body);
 assert(!hfs_json_parse(text,strlen(text),out));
 pt_frame(*out,s->fault);
 return 0;
}
static void pt_begin(const struct pt_step *steps,unsigned int nr)
{
 memset(&pt,0,sizeof(pt));
 pt.provider=(struct hfs_provider){reserve,unreserve,provider_leave,pt_verify};
 pt.session.provider=&pt.provider;pt.session.bridge_minor=4;pt.session.domain=&pt_domain;
 pt.session.enrollment.session=pt_sid;
 mutex_init(&pt.session.lock);mutex_init(&pt.session.retirement);INIT_LIST_HEAD(&pt.session.forgets);
 pt_saved=test_session;test_session=&pt.session;
 assert(!hfs_view_new(&pt.session,&generation));
 pt.control.view=pt.session.view;spin_lock_init(&pt.control.lock);
 assert(!hfs_buf_init(&pt.control.poll_payload,16384));
 pt.steps=steps;pt.nr_steps=nr;pt_ctl=&pt.control;
 warnings=0;last_warning[0]=0;
 pt.poll_pending=true; /* hfs_mmap_start queues the first poll */
}
static void pt_end(void)
{
 for(unsigned int i=0;i<ARRAY_SIZE(pt.control.pending);i++)hfs_json_free(pt.control.pending[i]);
 hfs_json_free(pt.control.last_event);hfs_buf_free(&pt.control.poll_payload);
 hfs_view_fence(pt.session.view);assert(!hfs_view_free(&pt.session));
 test_session=pt_saved;pt_ctl=NULL;
}
/* One poll work run. bu4: a poll reposted after a refused call waits 10 ms
 * (the retry never spins).
 */
static void pt_poll(void)
{
 unsigned int refused=pt.refused;
 pt.poll_pending=false;hfs_mmap_poll((struct work_struct *)&pt_ctl->poll);
 if(pt.refused!=refused && pt.poll_pending)assert(pt.poll_delay==msecs_to_jiffies(10));
}
static void pt_events(void) { pt.events_pending=false;hfs_mmap_events((struct work_struct *)&pt_ctl->events); }
/* Runs the queued works one at a time, the executor first, until nothing is
 * queued or only a poll beyond the script is (left queued: the worker
 * reposted). Bounded: a worker that keeps queueing aborts. Refused calls
 * (bu4) are bounded by the script, so they extend the bound.
 */
static void pt_run(void)
{
 for(unsigned int runs=0;;runs++){
  assert(runs<4*PT_MAX+pt.refused);
  if(pt.events_pending)pt_events();
  else if(pt.poll_pending && pt.step<pt.nr_steps)pt_poll();
  else break;
 }
}
/* A stopped worker: the queued poll, if any, sends nothing and queues
 * nothing; the executor takes nothing more.
 */
static void pt_settle_stopped(void)
{
 unsigned int taken=pt.nr_taken;
 pt.quiet=true;
 if(pt.poll_pending)pt_poll();
 if(pt.events_pending)pt_events();
 assert(!pt.poll_pending && !pt.events_pending && pt.nr_taken==taken);
 pt.quiet=false;
}
static bool pt_same(const u64 *a,const u64 *b,unsigned int n)
{
 for(unsigned int i=0;i<n;i++)if(a[i]!=b[i])return false;
 return true;
}
/* The after_sequence of every VIEW_WAIT sent, and every event taken, in order. */
static void pt_expect(const u64 *after,unsigned int nr_after,const u64 *taken,unsigned int nr_taken)
{
 if(pt.sent!=nr_after || !pt_same(pt.after,after,nr_after) ||
    pt.nr_taken!=nr_taken || !pt_same(pt.taken,taken,nr_taken)) {
  fprintf(stderr,"er4: sent %u (after",pt.sent);
  for(unsigned int i=0;i<pt.sent;i++)fprintf(stderr," %llu",(unsigned long long)pt.after[i]);
  fprintf(stderr,"), taken %u (",pt.nr_taken);
  for(unsigned int i=0;i<pt.nr_taken;i++)fprintf(stderr," %llu",(unsigned long long)pt.taken[i]);
  fprintf(stderr,")\n");abort();
 }
}
/* The worker stopped with err at step: view fenced, session blocked, one
 * line, nothing more sent or taken.
 */
static void pt_expect_stopped(int err,const char *where)
{
 char at[128];
 pt_settle_stopped();
 snprintf(at,sizeof(at),"error %d, exporter ERROR -, at %s (",err,where);
 assert(pt_ctl->error==err && pt.session.blocked && pt.session.view->phase==HFS_VIEW_FENCED);
 assert(warnings==1 && strstr(last_warning,at));
}
/* A healthy worker after its script: reposted, no error. */
static void pt_expect_live(u64 delivered)
{
 assert(!pt_ctl->error && !pt.session.blocked && pt.session.view->phase==HFS_VIEW_LIVE && !warnings);
 assert(pt.poll_pending && pt_ctl->delivered==delivered && pt_ctl->completed==delivered && !pt_ctl->count);
}
#define PT_NOTHING NULL,0U
/* After EMPTY the worker polls again, 10 ms later, for the same sequence;
 * an EVENT moves after_sequence to it and is taken once.
 */
static void pt_empty_repolls(void)
{
 static const struct pt_step steps[]={PT_NONE,PT_NONE,PT_EV(1,0x11),PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));pt_run();
 pt_expect(PT_LIST(0,0,0,1),PT_LIST(1));pt_expect_live(1);
 assert(pt.poll_delay==msecs_to_jiffies(10) && pt.verify_calls==1);
 pt_end();
}
/* A missed EMPTY: the host's recall moved on while an EMPTY was on its way
 * (a delayed reply, 3 s, past lib9p's 1 s window), or the host answered
 * EMPTY although it held the event (aq4's wrong-EMPTY order). Neither is a
 * delivery: the next poll asks after the same sequence and gets the event,
 * taken once. The gap from 3 to 7 is accepted.
 */
static void pt_missed_empty(void)
{
 static const struct pt_step steps[]={PT_EV(3,0x11),{.kind=PT_EMPTY,.delay=3000},PT_NONE,PT_EV(7,0x11),PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));pt_run();
 pt_expect(PT_LIST(0,3,3,3,7),PT_LIST(3,7));pt_expect_live(7);
 pt_end();
}
/* A malformed EMPTY is refused, not taken for "nothing yet": the worker
 * stops and keeps the reply; after_sequence stays.
 */
static void pt_bad_empty(void)
{
 static const char *const bodies[]={
  "{\"event\":{\"sequence\":2},\"status\":\"EMPTY\"}","{\"event\":null,\"extra\":1,\"status\":\"EMPTY\"}",
  "{\"event\":null,\"status\":\"DONE\"}","{\"event\":null,\"status\":\"empty\"}",
  "{\"event\":null}","{\"status\":\"EMPTY\"}",
 };
 for(unsigned int i=0;i<ARRAY_SIZE(bodies);i++) {
  struct pt_step steps[]={PT_EV(1,0x11),{.kind=PT_RAW,.raw=bodies[i]}};
  pt_begin(steps,ARRAY_SIZE(steps));pt_run();
  pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_stopped(-EPROTO,"VIEW_WAIT");
  assert(pt_ctl->delivered==1 && pt_ctl->completed==1 && pt_ctl->count==1);
  pt_end();
 }
}
/* A duplicate EVENT (here a delayed one) or an older one is refused -ESTALE:
 * the event was taken once, after_sequence stays.
 */
static void pt_stale_event(void)
{
 static const struct pt_step duplicate[]={PT_EV(2,0x11),{.kind=PT_EVENT,.sequence=2,.recall=0x11,.delay=3000}};
 static const struct pt_step older[]={PT_EV(5,0x11),PT_EV(4,0x11)};
 pt_begin(duplicate,ARRAY_SIZE(duplicate));pt_run();
 pt_expect(PT_LIST(0,2),PT_LIST(2));pt_expect_stopped(-ESTALE,"VIEW_WAIT");
 assert(pt_ctl->delivered==2 && pt_ctl->completed==2 && pt_ctl->count==1);
 pt_end();
 pt_begin(older,ARRAY_SIZE(older));pt_run();
 pt_expect(PT_LIST(0,5),PT_LIST(5));pt_expect_stopped(-ESTALE,"VIEW_WAIT");
 assert(pt_ctl->delivered==5 && pt_ctl->completed==5 && pt_ctl->count==1);
 pt_end();
}
static void pt_hook_refuse(void) { pt.verify_err=-EACCES; }
/* An EVENT of another session, channel, frame kind, minor or domain, an
 * untransported one, one without a native cell, sequence 0, a null recall,
 * or one the native verifier refuses: the worker stops, after_sequence
 * stays at the last accepted EVENT and nothing more is taken.
 */
static void pt_wrong_event(void)
{
 static const struct { struct pt_step step;int err;unsigned int verified; } cases[]={
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_SESSION},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_CHANNEL},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_KIND},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_MINOR},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_UNTRANSPORTED},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_CELL},-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.fault=PT_DOMAIN},-EPROTO,0},
  {PT_EV(0,0x11),-EPROTO,0},{PT_EV(2,0),-EPROTO,0},
  {{.kind=PT_EVENT,.sequence=2,.recall=0x11,.hook=pt_hook_refuse},-EACCES,1},
 };
 for(unsigned int i=0;i<ARRAY_SIZE(cases);i++) {
  struct pt_step steps[]={PT_EV(1,0x11),cases[i].step};
  pt_begin(steps,ARRAY_SIZE(steps));pt_run();
  pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_stopped(cases[i].err,"VIEW_WAIT");
  assert(pt_ctl->delivered==1 && pt_ctl->completed==1 && pt_ctl->count==1 && pt.verify_calls==1+cases[i].verified);
  pt_end();
 }
}
/* An EVENT of another recall than the one in progress is well formed, so
 * the poll accepts it; the executor (hfs_mmap_process, modelled) refuses it
 * and the worker stops: no further VIEW_WAIT, the event is not taken.
 */
static void pt_wrong_recall(void)
{
 static const struct pt_step steps[]={PT_EV(1,0x11),PT_EV(2,0x22)};
 pt_begin(steps,ARRAY_SIZE(steps));pt_run();
 pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_stopped(-ESTALE,"EVENT");
 assert(pt_ctl->delivered==2 && pt_ctl->completed==1 && pt_ctl->count==1 && pt.verify_calls==2);
 pt_end();
}
/* A transport error stops the worker, on the first poll or after an EVENT:
 * no reply to keep, nothing more sent. These are uncertain exchanges: the
 * command was sent, so hfs_control blocked the session. -EAGAIN included
 * (er4's case, kept): since bu4 the worker tells it from hfs_control's
 * refusal before sending by the blocked session, and does not retry it.
 * -ETIMEDOUT and -EHOSTDOWN are the 30 s timeouts of zq3-r29 R29-4.
 */
static void pt_transport_error(void)
{
 static const int errs[]={-ETIMEDOUT,-EHOSTDOWN,-EPROTO,-ESTALE,-EIO,-EAGAIN};
 static const struct pt_step first[]={{.kind=PT_ERROR,.err=-ETIMEDOUT}};
 for(unsigned int i=0;i<ARRAY_SIZE(errs);i++) {
  struct pt_step steps[]={PT_EV(1,0x11),{.kind=PT_ERROR,.err=errs[i]}};
  pt_begin(steps,ARRAY_SIZE(steps));pt_run();
  pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_stopped(errs[i],"VIEW_WAIT");
  assert(pt_ctl->delivered==1 && !pt_ctl->count && strstr(last_warning,"host status -,"));
  pt_end();
 }
 pt_begin(first,ARRAY_SIZE(first));pt_run();
 pt_expect(PT_LIST(0),PT_NOTHING);pt_expect_stopped(-ETIMEDOUT,"VIEW_WAIT");
 assert(!pt_ctl->delivered && !pt_ctl->count);
 pt_end();
}
/* bu4: hfs_control refuses -EAGAIN before sending while all 16 reserved
 * cells are busy; the session is not blocked. The worker survives: it polls
 * again 10 ms later (pt_poll checks the delay) for the same after_sequence,
 * on the first poll, after an EVENT and after an EMPTY. No fence, no line.
 */
static void pt_busy_retry(void)
{
 static const struct pt_step steps[]={PT_BUSY(1),PT_EV(1,0x11),PT_BUSY(2),PT_NONE,PT_BUSY(1),PT_EV(2,0x11),PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));pt_run();
 pt_expect(PT_LIST(0,1,1,2),PT_LIST(1,2));pt_expect_live(2);
 assert(pt.refused==4);
 pt_end();
}
/* bu4: the retry is bounded. HFS_POLL_BUSY_RETRIES_MAX refusals in a row
 * are all retried, and a reply starts the count again: the worker stays
 * live through two such runs. One refusal more in a row stops it for good
 * with -EAGAIN (view fenced, session blocked), after exactly that many
 * calls, and its line says the retries were exhausted.
 */
static void pt_busy_bounded(void)
{
 static const struct pt_step within[]={PT_BUSY(HFS_POLL_BUSY_RETRIES_MAX),PT_EV(1,0x11),
  PT_BUSY(HFS_POLL_BUSY_RETRIES_MAX),PT_NONE};
 static const struct pt_step beyond[]={PT_EV(1,0x11),PT_BUSY(HFS_POLL_BUSY_RETRIES_MAX+1)};
 pt_begin(within,ARRAY_SIZE(within));pt_run();
 pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_live(1);
 assert(pt.refused==2*HFS_POLL_BUSY_RETRIES_MAX && !pt_ctl->poll_busy);
 pt_end();
 pt_begin(beyond,ARRAY_SIZE(beyond));pt_run();
 pt_expect(PT_LIST(0),PT_LIST(1));pt_expect_stopped(-EAGAIN,"VIEW_WAIT busy retries exhausted");
 assert(pt.refused==HFS_POLL_BUSY_RETRIES_MAX+1 && pt_ctl->delivered==1 && !pt_ctl->count);
 pt_end();
}
static void pt_hook_block(void) { hfs_session_mark_blocked(&pt.session); }
static void pt_hook_stop(void);
/* bu4: no retry while the session is blocked. Here another exchange blocked
 * it while this VIEW_WAIT was refused -EAGAIN: the worker stops at once
 * (pt_transport_error has the -EAGAIN of an uncertain VIEW_WAIT itself).
 * And a refusal while stopping is neither reposted nor an error.
 */
static void pt_busy_blocked(void)
{
 static const struct pt_step blocked[]={PT_EV(1,0x11),{.kind=PT_REFUSED,.err=-EAGAIN,.hook=pt_hook_block}};
 static const struct pt_step stopping[]={PT_EV(1,0x11),{.kind=PT_REFUSED,.err=-EAGAIN,.hook=pt_hook_stop}};
 pt_begin(blocked,ARRAY_SIZE(blocked));pt_run();
 pt_expect(PT_LIST(0),PT_LIST(1));pt_expect_stopped(-EAGAIN,"VIEW_WAIT");
 assert(pt.refused==1 && pt_ctl->delivered==1 && !pt_ctl->count);
 pt_end();
 pt_begin(stopping,ARRAY_SIZE(stopping));pt_run();
 assert(!pt.poll_pending && !pt.events_pending);
 pt_expect(PT_LIST(0),PT_LIST(1));pt_settle_stopped();
 assert(pt.refused==1 && !pt_ctl->error && !warnings && !pt.session.blocked);
 pt_end();
}
/* bu4: only -EAGAIN is retried. Any other errno hfs_control returns before
 * sending (the session not blocked) stops the worker at once, as before;
 * -ETIMEDOUT and -EHOSTDOWN (-110, -112) among them.
 */
static void pt_refused_fatal(void)
{
 static const int errs[]={-ETIMEDOUT,-EHOSTDOWN,-ENOMEM,-EBUSY,-ESTALE,-EIO};
 for(unsigned int i=0;i<ARRAY_SIZE(errs);i++) {
  struct pt_step steps[]={PT_EV(1,0x11),{.kind=PT_REFUSED,.err=errs[i]}};
  pt_begin(steps,ARRAY_SIZE(steps));pt_run();
  pt_expect(PT_LIST(0),PT_LIST(1));pt_expect_stopped(errs[i],"VIEW_WAIT");
  assert(pt.refused==1 && pt_ctl->delivered==1 && !pt_ctl->count);
  pt_end();
 }
}
/* The poll reposts before the executor acknowledges: three accepted EVENTs
 * wait in the queue; a fourth poll sends nothing and is not reposted until
 * the executor takes one. Then every event is taken once, in order.
 */
static void pt_full_queue(void)
{
 static const struct pt_step steps[]={PT_EV(1,0x11),PT_EV(2,0x11),PT_EV(3,0x11),PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));
 pt_poll();pt_poll();pt_poll();
 assert(pt.sent==3 && pt_ctl->count==3 && pt.poll_pending && !pt.nr_taken);
 pt_poll();
 assert(pt.sent==3 && !pt.poll_pending);
 pt_events();
 assert(pt.nr_taken==1 && pt.poll_pending);
 pt_run();
 pt_expect(PT_LIST(0,1,2,3),PT_LIST(1,2,3));pt_expect_live(3);
 pt_end();
}
/* The executor retries a busy event (-EAGAIN, -EBUSY) and still takes it
 * once; the poll goes on meanwhile.
 */
static void pt_executor_retry(void)
{
 static const struct pt_step steps[]={PT_EV(1,0x11),PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));
 pt.process_err[0]=-EAGAIN;pt.process_err[1]=-EBUSY;pt_run();
 pt_expect(PT_LIST(0,1),PT_LIST(1));pt_expect_live(1);
 assert(pt.process_calls==3);
 pt_end();
}
static void pt_hook_executor(void) { pt_events(); }
/* The executor takes EVENT 1 while the next VIEW_WAIT is in flight (both
 * queues run at once): that poll asked after 1, its EVENT 2 is taken once.
 */
static void pt_race_executor(void)
{
 static const struct pt_step steps[]={PT_EV(1,0x11),{.kind=PT_EVENT,.sequence=2,.recall=0x11,.hook=pt_hook_executor},PT_NONE};
 pt_begin(steps,ARRAY_SIZE(steps));
 pt_poll();pt_poll();
 assert(pt.nr_taken==1 && pt_ctl->count==1);
 pt_run();
 pt_expect(PT_LIST(0,1,2),PT_LIST(1,2));pt_expect_live(2);
 pt_end();
}
static void pt_hook_fail(void) { hfs_mmap_fail_event(pt_ctl,-ESTALE,"DRAINED"); }
/* The executor fails (a recall step refused) while a VIEW_WAIT is in
 * flight. Its reply is never delivered: an EVENT is kept, not taken, an
 * EMPTY dropped, and no VIEW_WAIT follows.
 */
static void pt_race_fence(void)
{
 static const struct pt_step event[]={{.kind=PT_EVENT,.sequence=1,.recall=0x11,.hook=pt_hook_fail}};
 static const struct pt_step empty[]={{.kind=PT_EMPTY,.hook=pt_hook_fail}};
 pt_begin(event,ARRAY_SIZE(event));pt_run();
 pt_expect(PT_LIST(0),PT_NOTHING);pt_expect_stopped(-ESTALE,"DRAINED");
 assert(pt_ctl->count==1 && !pt.process_calls && !pt_ctl->completed);
 pt_end();
 pt_begin(empty,ARRAY_SIZE(empty));pt_run();
 pt_expect(PT_LIST(0),PT_NOTHING);pt_expect_stopped(-ESTALE,"DRAINED");
 assert(!pt_ctl->count && !pt_ctl->delivered && !pt.process_calls);
 pt_end();
}
static void pt_hook_stop(void) { WRITE_ONCE(pt_ctl->stopping,true); }
/* Shutdown (stopping, as hfs_mmap_prepare_retire and hfs_mmap_stop set it):
 * a poll that has not run sends nothing; an EMPTY in flight is not
 * reposted; an EVENT in flight is kept for inspection, not taken; nothing
 * is queued after either and the worker records no error.
 */
static void pt_shutdown(void)
{
 static const struct pt_step none[]={PT_NONE};
 static const struct pt_step empty[]={PT_EV(1,0x11),{.kind=PT_EMPTY,.hook=pt_hook_stop}};
 static const struct pt_step event[]={PT_EV(1,0x11),{.kind=PT_EVENT,.sequence=2,.recall=0x11,.hook=pt_hook_stop}};
 pt_begin(none,ARRAY_SIZE(none));pt_ctl->stopping=true;pt_settle_stopped();
 assert(!pt.sent && !pt_ctl->error);
 pt_end();
 pt_begin(empty,ARRAY_SIZE(empty));pt_run();
 assert(!pt.poll_pending && !pt.events_pending);
 pt_expect(PT_LIST(0,1),PT_LIST(1));pt_settle_stopped();
 assert(!pt_ctl->error && !warnings && pt_ctl->delivered==1 && !pt_ctl->count);
 pt_end();
 pt_begin(event,ARRAY_SIZE(event));pt_run();
 assert(!pt.poll_pending && !pt.events_pending);
 pt_expect(PT_LIST(0,1),PT_LIST(1));pt_settle_stopped();
 assert(!pt_ctl->error && !warnings && pt_ctl->completed==1 && pt_ctl->count==1);
 pt_end();
}
/* f45: each event the executor finishes is one timing record (retries
 * counted, not recorded apart); the ring keeps the newest 128, a clock
 * already committed commits nothing, and the kernfs text frames them.
 */
static void pt_timing(void)
{
 static const struct pt_step steps[]={PT_EV(1,0x11),PT_EV(2,0x11),PT_NONE};
 static struct seq_file text;
 struct hfs_recall_timings *t=&hfs_recall_timings;
 u64 before=t->records,retries=t->retries,failed=t->failed;
 char line[160];
 pt_begin(steps,ARRAY_SIZE(steps));
 pt.process_err[0]=-EAGAIN;pt_run();
 pt_expect(PT_LIST(0,1,2),PT_LIST(1,2));pt_expect_live(2);
 assert(t->records==before+2 && t->retries==retries+1 && t->failed==failed);
 for(unsigned int i=0;i<2;i++){
  const struct hfs_recall_timing *r=&t->ring[(before+i)%HFS_RECALL_TIMING_RING];
  assert(r->sequence==i+1 && r->attempts==(i?1U:2U) && !r->result);
  assert(!strcmp(r->event,"RECALL") && !strcmp(r->ack,"-") && !r->status[0]);
  assert(uuid_equal(&r->session,&pt_sid) && r->arrival_ns && r->arrival_real_ns);
  assert(r->start_ns>=r->arrival_ns && r->done_ns>=r->start_ns && !r->ack_send_ns);
 }
 assert(!pt_ctl->event_clock.json); /* committed */
 hfs_mmap_timing_done(&pt_ctl->event_clock,-EIO);
 assert(t->records==before+2 && t->failed==failed);
 pt_end();
 memset(&text,0,sizeof(text));
 assert(!hfs_mmap_timing_show(&text,NULL));
 assert(!strncmp(text.text,"hfs_recall_timing_v1 records=",29));
 snprintf(line,sizeof(line),"\nrecord n=%llu ",(unsigned long long)before);
 assert(strstr(text.text,line) && strstr(text.text," sequence=1 event=RECALL ack=- status=- result=0 "));
 assert(strstr(text.text," attempts=2\n") && strstr(text.text,"\nhist stop_wait count="));
 snprintf(line,sizeof(line),"\nend records=%llu\n",(unsigned long long)t->records);
 assert(strstr(text.text,line));
 /* A full ring overwrites its oldest records. */
 struct hfs_recall_clock clock={0};
 for(unsigned int i=0;i<HFS_RECALL_TIMING_RING+72;i++){
  clock.json=(const struct hfs_json *)&clock;clock.record.sequence=1000+i;
  strscpy(clock.record.event,"REOPEN",sizeof(clock.record.event));
  hfs_mmap_timing_done(&clock,0);
 }
 memset(&text,0,sizeof(text));
 assert(!hfs_mmap_timing_show(&text,NULL));
 unsigned int lines=0;
 for(const char *at=text.text;(at=strstr(at,"\nrecord n="));at++)lines++;
 assert(lines==HFS_RECALL_TIMING_RING);
 snprintf(line,sizeof(line)," sequence=%u ",1000+HFS_RECALL_TIMING_RING+71);
 assert(strstr(text.text,line) && !strstr(text.text," sequence=1000 "));
}
/* er4, bu4: every poll worker case, each on a fresh session and view. */
static void poll_worker_checks(void)
{
 assert(!hfs_json_parse(pt_domain_text,strlen(pt_domain_text),&pt_domain.json));
 pt_empty_repolls();pt_missed_empty();pt_bad_empty();pt_stale_event();pt_wrong_event();
 pt_wrong_recall();pt_transport_error();pt_busy_retry();pt_busy_bounded();pt_busy_blocked();pt_refused_fatal();
 pt_full_queue();pt_executor_retry();pt_timing();
 pt_race_executor();pt_race_fence();pt_shutdown();
 hfs_json_free(pt_domain.json);pt_domain.json=NULL;
}
