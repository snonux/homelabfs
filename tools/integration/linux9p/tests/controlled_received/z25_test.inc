/* SPDX-License-Identifier: GPL-2.0-only */
/* z25 (zq3-r34 R34-1, zq3-r37 R37-1): a recall's STOP waits only for
 * admitted view tokens, never for a syscall's published observation, so the
 * view can leave LIVE between hfs_begin and a later step of the same
 * syscall. Two such steps need a LIVE view and returned -EAGAIN to
 * userspace at once, with no log line:
 *
 * - hfs_call_prepare's view stamp, before the request is numbered;
 * - hfs_inode_get's registration of a new inode, after the host committed.
 *
 * Both now wait for the view to settle (hfs_view_live_wait) and go on. The
 * cases run the actual hfs_call, hfs_view.c and (from et4_test.inc's
 * et4_inode_sites) hfs_lookup_once and hfs_inode_get; a concurrent thread
 * stands in for the recall's REOPEN. Before z25 the first case ends with
 * -EAGAIN at once and the LOOKUP in et4_inode_sites gives -11.
 */
struct z25_reopen {
 struct hfs_view *view;
 unsigned delay_ms;
 bool arm_allocation_failure;
 pthread_t thread;
 _Atomic bool reopened;
};

/* True if the last eagain-exit line printed is exactly this one (after the
 * session uuid): the grep contract of docs/lab/zq3-run-plan.md. */
static bool z25_last_line(const char *op,const char *site,u64 number) {
 char want[160];
 snprintf(want,sizeof(want)," eagain-exit op=%s site=%s number=%llu (-EAGAIN)\n",op,site,(unsigned long long)number);
 const char *at=strstr(primitive_note_last,want);
 return !strncmp(primitive_note_last,"9p-hfs: session ",16)&&at&&!at[strlen(want)];
}

/* The recall's REOPEN: back to LIVE under view->lock, as hfs_view_reopen
 * sets it. wake_up_all is a no-op here; the waits poll. */
static void *z25_reopen(void *arg) {
 struct z25_reopen *r=arg;unsigned long flags;
 usleep(r->delay_ms*1000U);
 spin_lock_irqsave(&r->view->lock,flags);
 r->view->phase=HFS_VIEW_LIVE;
 if(r->arm_allocation_failure)hfs_test_alloc_fail=hfs_test_alloc_call+1;
 atomic_store(&r->reopened,true);
 spin_unlock_irqrestore(&r->view->lock,flags);
 return NULL;
}

/* Put view into a recall phase now and reopen it after delay_ms. */
static void z25_recall(struct z25_reopen *r,struct hfs_view *view,unsigned delay_ms,bool arm) {
 unsigned long flags;
 r->view=view;r->delay_ms=delay_ms;r->arm_allocation_failure=arm;atomic_store(&r->reopened,false);
 spin_lock_irqsave(&view->lock,flags);
 view->phase=HFS_VIEW_RECALLING;
 spin_unlock_irqrestore(&view->lock,flags);
 assert(!pthread_create(&r->thread,NULL,z25_reopen,r));
}

static void z25_recall_join(struct z25_reopen *r) { assert(!pthread_join(r->thread,NULL)); }

/* One GETATTR-shaped hfs_call on the fixture session; the arguments never
 * reach the host in these cases. */
static int z25_call(struct fixture_session *f) {
 struct hfs_buf args;struct hfs_json *out=NULL;
 assert(!hfs_args_init(&args));hfs_buf_literal(&args,"{}");
 int err=hfs_call(f->session,"GETATTR",&args,&f->credential,false,&out);
 assert(!out);hfs_buf_free(&args);
 return err;
}

/* The view is in a recall when the request would be stamped. The call drops
 * its request, waits for the reopen and starts over, where the injected
 * allocation failure ends it before any claim, cell or native byte. Before
 * z25: -EAGAIN at once. Nothing stays charged or queued. */
static void z25_call_waits(struct fixture_session *f) {
 struct hfs_session *s=f->session;struct z25_reopen r;
 assert(!s->view&&!hfs_view_new_unbound(s)&&s->view);
 u64 claim=s->next_claim,cell=s->next_cell,bytes=hfs_controlled_ordinary_used;
 u32 credits=hfs_controlled_nr_credits,requests=s->nr_requests;
 unsigned long start=jiffies;
 z25_recall(&r,s->view,50,true);
 int err=z25_call(f);
 if(err!=-ENOMEM){fprintf(stderr,"z25 call during a recall gave %d after %lu ms, want %d after the reopen\n",err,jiffies-start,-ENOMEM);abort();}
 assert(atomic_load(&r.reopened)&&jiffies-start>=50);
 z25_recall_join(&r);
 assert(s->next_claim==claim&&s->next_cell==cell&&s->nr_requests==requests&&!s->allocation_pending);
 assert(list_empty(&s->allocation_waiters)&&!s->blocked);
 assert(hfs_controlled_nr_credits==credits&&hfs_controlled_ordinary_used==bytes);
}

/* Negative cases: what must not wait.
 * - An UNBOUND view has no recall to wait for: the old -EAGAIN, at once.
 * - A fenced view refuses for good: -ESTALE, at once (before z25 -EAGAIN).
 * Neither numbers a claim or takes a cell. */
static void z25_call_refuses(struct fixture_session *f) {
 struct hfs_session *s=f->session;
 assert(!s->view&&!hfs_view_new_unbound(s)&&s->view);
 u64 claim=s->next_claim,cell=s->next_cell;
 unsigned long start=jiffies;unsigned lines=primitive_note_lines;
 assert(z25_call(f)==-EAGAIN&&jiffies-start<1000);
 /* The grep contract: exactly the UNBOUND exit's own line. */
 assert(primitive_note_lines==lines+1&&z25_last_line("GETATTR","call-view-unbound",0));
 hfs_view_fence(s->view);start=jiffies;
 int err=z25_call(f);
 if(err!=-ESTALE){fprintf(stderr,"z25 call on a fenced view gave %d, want %d\n",err,-ESTALE);abort();}
 assert(jiffies-start<1000&&s->next_claim==claim&&s->next_cell==cell&&!s->allocation_pending);
}

#if Z25_VIEW_WAIT
/* The bound: a recall that does not end stops the wait at its deadline with
 * -ETIMEDOUT and no token kept; a view that is LIVE costs no wait. */
static void z25_wait_bounded(struct fixture_session *f) {
 struct hfs_session *s=f->session;unsigned long flags,start;
 assert(!s->view&&!hfs_view_new_unbound(s)&&s->view);
 spin_lock_irqsave(&s->view->lock,flags);s->view->phase=HFS_VIEW_STOPPED;spin_unlock_irqrestore(&s->view->lock,flags);
 start=jiffies;
 assert(hfs_call_view_wait(s,"GETATTR",start+40)==-ETIMEDOUT&&jiffies-start>=40&&jiffies-start<2000);
 assert(!s->view->active);
 spin_lock_irqsave(&s->view->lock,flags);s->view->phase=HFS_VIEW_LIVE;spin_unlock_irqrestore(&s->view->lock,flags);
 start=jiffies;
 assert(!hfs_call_view_wait(s,"GETATTR",start+40)&&jiffies-start<40&&!s->view->active);
 /* Only -HFS_EVIEW and -HFS_EWINDOW start a call over. */
 bool retired=false;int err=-EAGAIN;
 assert(!hfs_call_again(s,"GETATTR",start+40,&retired,&err)&&err==-EAGAIN&&!retired);
 err=-HFS_EVIEW;assert(hfs_call_again(s,"GETATTR",jiffies+40,&retired,&err)&&!err&&!retired);
}
#endif

/* One reserved (or ordinary) control request while every cell of its class
 * is in flight: refused -EAGAIN before anything is sent. */
static void z25_refused(struct hfs_session *s,const char *operation,bool reserved) {
 struct hfs_buf payload={.data="{}",.len=2};struct hfs_json *reply=NULL;u64 cell=s->next_cell;
 int err=hfs_control(s,operation,&payload,reserved,&reply);
 if(err!=-EAGAIN||reply||s->next_cell!=cell){fprintf(stderr,"z25 %s with busy cells gave %d, want %d and nothing sent\n",operation,err,-EAGAIN);abort();}
}

/* One VIEW_QUERY round of an admitted view ticket while every reserved cell
 * is in flight: the actual hfs_view_exchange_send, refused before anything
 * is sent. */
static void z25_round_refused(struct hfs_session *s,struct hfs_view_ticket *ticket) {
 struct hfs_buf payload={.data="{}",.len=2};struct hfs_json *reply=NULL;int body,check;
 struct hfs_view_round round={.op="VIEW_QUERY",.sent=&payload,.control=true};
 ticket->uncertain=false;
 assert(hfs_view_exchange_send(s,ticket,&round,&reply,&body,&check)==-EAGAIN&&!reply&&ticket->uncertain);
}

/* Review round 2: the event executor retries a DIRTY_FREEZE every 10 ms
 * without a bound, and its admitted ticket's rounds are VIEW_QUERY, the same
 * wire name as a syscall's lease round. Classified by that name they shared
 * one rate limit, so the executor's retries could hide the syscall's line.
 * Sites now go by whom the ticket serves. */
static void z25_origin_limits(struct hfs_session *s) {
 struct hfs_view_ticket freeze={.session=s,.admitted=true,.number=5,.operation="DIRTY_FREEZE"};
 struct hfs_view_ticket acquire={.session=s,.admitted=true,.number=6,.operation="VIEW_ACQUIRE"};
 unsigned lines=primitive_note_lines;
#if Z25_ORIGIN
 acquire.syscall=true;
#endif
 for(unsigned i=0;i<40;i++)z25_round_refused(s,&freeze);
 assert(primitive_note_lines==lines+10); /* the worker's own site, limited */
 z25_round_refused(s,&acquire);
 if(primitive_note_lines!=lines+11||!z25_last_line("VIEW_QUERY","view-round-refused",6)){
  fprintf(stderr,"z25 a syscall's VIEW_QUERY round refused after a DIRTY_FREEZE ticket's retried rounds printed no line of its own\n");abort();}
#if Z25_ORIGIN
 assert(strstr(primitive_note_last," site=view-round-refused number=6 "));
 primitive_note_epoch++;lines=primitive_note_lines;
 z25_round_refused(s,&freeze);assert(z25_last_line("VIEW_QUERY","view-round-refused-internal",5));
 /* Review round 3: close(2) gets DESCRIPTION_CLOSE's error (hfs_flush) and
  * no cleanup opcode is retried, so they print at the syscall sites, with
  * the fence's cause and its owner's claim. */
 {
  struct hfs_request owner={.number=7,.earmarked=true};
  assert(!s->allocation_pending&&!s->closing&&!s->allocation_uncertain);
  s->allocation_pending=&owner;hfs_call_eagain_note(s,"DESCRIPTION_CLOSE");s->allocation_pending=NULL;
  if(!z25_last_line("DESCRIPTION_CLOSE","call-fence-earmarked",7)){
   fprintf(stderr,"z25 close(2)'s DESCRIPTION_CLOSE under an earmarked fence did not print call-fence-earmarked with the owner's claim: %s",primitive_note_last);abort();}
  hfs_request_eagain_note(s,"DESCRIPTION_CLOSE",'R',4,-EAGAIN);assert(z25_last_line("DESCRIPTION_CLOSE","call-rejected",4));
  hfs_request_eagain_note(s,"FORGET",'Q',4,-EAGAIN);assert(z25_last_line("FORGET","query-refused",4));
 }
 /* The executor's DRAIN_WRITE (hfs_request_run only; hfs_call refuses the
  * opcode) has one site of its own at every stage, so a syscall's stage
  * site keeps its limit; another err prints nothing. */
 primitive_note_epoch++;lines=primitive_note_lines;
 for(unsigned i=0;i<10;i++){
  hfs_request_eagain_note(s,"DRAIN_WRITE",'A',3,-EAGAIN);hfs_request_eagain_note(s,"DRAIN_WRITE",'C',3,-EAGAIN);
  hfs_request_eagain_note(s,"DRAIN_WRITE",'Q',3,-EAGAIN);hfs_request_eagain_note(s,"DRAIN_WRITE",'T',3,-EAGAIN);
  hfs_request_eagain_note(s,"GETATTR",'C',3,-EIO);
 }
 assert(primitive_note_lines==lines+10&&z25_last_line("DRAIN_WRITE","drain-write-internal",3));
 hfs_request_eagain_note(s,"CREATE",'A',8,-EAGAIN);assert(z25_last_line("CREATE","allocate-refused",8));
 hfs_request_eagain_note(s,"CREATE",'C',8,-EAGAIN);assert(z25_last_line("CREATE","call-refused",8));
 hfs_request_eagain_note(s,"CREATE",'R',8,-EAGAIN);assert(z25_last_line("CREATE","call-rejected",8));
 hfs_request_eagain_note(s,"LOOKUP",'Q',9,-EAGAIN);assert(z25_last_line("LOOKUP","query-refused",9));
 hfs_request_eagain_note(s,"LOOKUP",'T',9,-EAGAIN);assert(z25_last_line("LOOKUP","terminal-result",9));
 assert(primitive_note_lines==lines+15);
#endif
}

/* Review rounds 1 and 2: printk's rate limit belongs to each expansion of
 * hfs_eagain_note, so sites that share an expansion share its 10 lines per
 * 5 s, and a retried refusal can hide the one that reaches a syscall. Now:
 * - the poll's VIEW_WAIT and the executor's VIEW_ACK print no line;
 * - at the cell layer, which sees only the wire name, the operations that
 *   serve both a syscall and a worker print nothing; the layer that knows
 *   the origin prints (z25_origin_limits);
 * - every other operation prints at its cell class's -internal site;
 * - each of hfs_call's sites has its own limit. */
static void z25_site_limits(struct fixture_session *f) {
 struct hfs_session *s=f->session;
 for(unsigned i=0;i<ARRAY_SIZE(s->cells);i++){s->cells[i].active=true;s->cells[i].ack_ready=false;s->cells[i].reserved=false;}
 primitive_note_epoch++; /* every limit starts afresh, whatever ran before */
 z25_origin_limits(s);
 primitive_note_epoch++;
 unsigned lines=primitive_note_lines;
 for(unsigned i=0;i<40;i++){z25_refused(s,"VIEW_WAIT",true);z25_refused(s,"VIEW_ACK",true);}
 assert(primitive_note_lines==lines); /* the retry storm is silent */
 z25_refused(s,"VIEW_QUERY",true);z25_refused(s,"VIEW_ACQUIRE",false);z25_refused(s,"ALLOCATE",false);
 assert(primitive_note_lines==lines); /* their own layers print, not this one */
 for(unsigned i=0;i<40;i++)z25_refused(s,"VIEW_RETIRE",true);
 assert(primitive_note_lines==lines+10&&z25_last_line("VIEW_RETIRE","control-cells-busy-internal",s->next_cell));
 /* Another operation at a used-up site shares its limit: no line. */
 z25_refused(s,"VIEW_RELEASE",true);
 assert(primitive_note_lines==lines+10);
 z25_refused(s,"DIRTY_RESERVE",false);
 assert(primitive_note_lines==lines+11&&z25_last_line("DIRTY_RESERVE","ordinary-cells-busy-internal",s->next_cell));
#if Z25_VIEW_WAIT
 /* hfs_call's own line: a burst of call-exit, then each fence site. */
 struct hfs_request owner={.number=7,.earmarked=true};
 assert(!s->allocation_pending&&!s->closing&&!s->allocation_uncertain);
 lines=primitive_note_lines;
 for(unsigned i=0;i<40;i++)hfs_call_eagain_note(s,"GETATTR");
 assert(primitive_note_lines==lines+10&&z25_last_line("GETATTR","call-exit",0));
 s->allocation_pending=&owner;hfs_call_eagain_note(s,"CREATE");
 if(!z25_last_line("CREATE","call-fence-earmarked",7)){fprintf(stderr,"z25 an earmarked fence after a call-exit burst printed no line of its own\n");abort();}
 owner.earmarked=false;hfs_call_eagain_note(s,"CREATE");assert(z25_last_line("CREATE","call-fence-pending",7));
 owner.allocation_failed=true;hfs_call_eagain_note(s,"CREATE");assert(z25_last_line("CREATE","call-fence-failed",7));
 s->allocation_uncertain=true;hfs_call_eagain_note(s,"CREATE");assert(z25_last_line("CREATE","call-fence-uncertain",7));
 s->closing=true;hfs_call_eagain_note(s,"CREATE");assert(z25_last_line("CREATE","call-fence-closing",7));
 assert(primitive_note_lines==lines+15);
 s->allocation_pending=NULL;s->closing=s->allocation_uncertain=false;
#endif
}

static void z25_view_regression(struct fixture_session *f) {
 bool passed=regression_child("z25-call-waits",z25_call_waits,f);
 passed&=regression_child("z25-call-refuses",z25_call_refuses,f);
 passed&=regression_child("z25-site-limits",z25_site_limits,f);
#if Z25_VIEW_WAIT
 passed&=regression_child("z25-wait-bounded",z25_wait_bounded,f);
#endif
 assert(passed);
 fprintf(stderr,"PASS: z25 view in a recall: hfs_call waits for the reopen and starts over with nothing charged, an UNBOUND view keeps -EAGAIN with its line, a fenced one is -ESTALE, the wait is bounded; each eagain-exit site has its own rate limit and a retried VIEW_WAIT prints none\n");
}

/* For et4_inode_sites: the next new inode's registration meets a view in a
 * recall that reopens after z25_inode_recall_ms (0: not armed; one shot).
 * et4's iget5_locked fixture calls z25_inode_recall once it attached the
 * view. */
static unsigned z25_inode_recall_ms;
/* For et4's iget5_locked fixture: the next new inode meets an UNBOUND view
 * (one shot). */
static bool z25_inode_unbound;
static struct z25_reopen z25_inode_reopen;
static void z25_inode_recall(struct hfs_view *view) {
 unsigned delay=z25_inode_recall_ms;
 if(!delay)return;
 z25_inode_recall_ms=0;
 z25_recall(&z25_inode_reopen,view,delay,false);
}
