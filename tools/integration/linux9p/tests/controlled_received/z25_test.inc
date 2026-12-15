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
 unsigned long start=jiffies;
 assert(z25_call(f)==-EAGAIN&&jiffies-start<1000);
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

static void z25_view_regression(struct fixture_session *f) {
 bool passed=regression_child("z25-call-waits",z25_call_waits,f);
 passed&=regression_child("z25-call-refuses",z25_call_refuses,f);
#if Z25_VIEW_WAIT
 passed&=regression_child("z25-wait-bounded",z25_wait_bounded,f);
#endif
 assert(passed);
 fprintf(stderr,"PASS: z25 view in a recall: hfs_call waits for the reopen and starts over with nothing charged, an UNBOUND view keeps -EAGAIN, a fenced one is -ESTALE, the wait is bounded\n");
}

/* For et4_inode_sites: the next new inode's registration meets a view in a
 * recall that reopens after z25_inode_recall_ms (0: not armed; one shot).
 * et4's iget5_locked fixture calls z25_inode_recall once it attached the
 * view. */
static unsigned z25_inode_recall_ms;
static struct z25_reopen z25_inode_reopen;
static void z25_inode_recall(struct hfs_view *view) {
 unsigned delay=z25_inode_recall_ms;
 if(!delay)return;
 z25_inode_recall_ms=0;
 z25_recall(&z25_inode_reopen,view,delay,false);
}
