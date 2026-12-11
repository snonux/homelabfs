/* rx4 (vv4 step S4, docs/design/vv4-family-retirement.md 3.7): view family
 * places in live mode, on the actual capture, ticket, record-release and
 * retirement-round code with the real 0005 ledger. The session is in live
 * mode because the rig's signed enrollment carries Bounds.LiveFamilies
 * (sourceRigLiveFamilies on the Go side): the guest read it with
 * hfs_go_bounds, checked the profile hash over it and copied it into this
 * mount's enrollment. Nothing here sets session->enrollment.live_families,
 * except PLACE_BOUND below, which a test uses to play a guest that ignores it.
 *
 * PLACE_SETS <n> <live>: n new processes, one at a time, as ct4's
 * FAMILY_SETS. Each is captured and prepares the two tickets of a lease,
 * which creates its two families and takes two places, and gives the
 * tickets back with the families' counters as one answered and retired
 * ticket leaves them. Then
 *   - with live 0 it exits: the exit hook's mark, its PROCESS_EXIT unit
 *     returned, and the actual end of an answered PROCESS_EXIT
 *     (hfs_process_exit_answered). Its families still name it, so the record
 *     stays, marked answered, and keeps its places;
 *   - the actual hfs_view_retire round follows, which releases an exited
 *     set's families and, with the second, its record and both places.
 * It stops at the first refusal, which must be clean (no block).
 *
 * Guest-local, like FAMILY_SETS: no VIEW_ACQUIRE and no PROCESS_EXIT is sent
 * for the sets (the rig's host admits only the credentials it was started
 * with), so the host creates no row for them and its LiveFamilies + 1 row
 * bound is not what a refusal here meets. The host drops no row before vv4
 * step S3 anyway.
 *
 * The reply: the sets that ran, the refusal, the session's families and
 * process records, the places it holds (nr_view_families), the places its
 * records carry (family_places; a family without a record carries none),
 * the session's live_families, and both lanes' slots.
 *
 * PLACE_BOUND <n> (5y4): the session counts its places against n from now on
 * instead of the signed LiveFamilies. It is the one place where the rig
 * sets session->enrollment.live_families, and it makes this guest a
 * non-conforming one on purpose: a guest that ignores its bound (design
 * section 4, "a guest that claims a place back early") is the only one that
 * can meet the host's LiveFamilies + 1 row bound, so the host's refusal
 * cannot be shown from the guest without it. Only the count's limit
 * changes; the mode stays live (n > 0) and the host's enrollment is
 * untouched.
 */
static bool rx4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 if(!strcmp(operation,"PLACE_BOUND")){
  unsigned bound=0;assert(sscanf(tail,"%u",&bound)==1&&bound>0&&f->session->enrollment.live_families);
  mutex_lock(&f->session->lock);f->session->enrollment.live_families=bound;mutex_unlock(&f->session->lock);
  done(id,0,NULL,0);return true;
 }
 if(strcmp(operation,"PLACE_SETS"))return false;
 static struct pid pids[1024];static unsigned nr_pids;
 struct hfs_session *s=f->session;unsigned want=0,live=0,sets=0,families=0,processes=0,places=0;int err=0;
 struct pid *saved=primitive_current_task.pid;
 assert(sscanf(tail,"%u %u",&want,&live)==2);
 while(sets<want){
  struct hfs_cred *cred=NULL;struct hfs_view_ticket *acquire=NULL,*release=NULL;
  assert(nr_pids<ARRAY_SIZE(pids));
  struct pid *pid=&pids[nr_pids++];pid->number=7000+(int)nr_pids;pid->refs=1;
  primitive_current_task.pid=pid;
  err=hfs_capture(s,&init_user_ns,&cred);
  if(!err)err=hfs_view_ticket_prepare(s,cred,false,&acquire);
  if(!err)err=hfs_view_ticket_prepare(s,cred,true,&release);
  mutex_lock(&s->lock);
  if(acquire){acquire->family->next=2;acquire->family->floor=1;}
  if(release){release->family->next=2;release->family->floor=1;}
  mutex_unlock(&s->lock);
  hfs_view_ticket_put(release);hfs_view_ticket_put(acquire);hfs_cred_free(cred);
  primitive_current_task.pid=saved;
  if(err){assert(!s->blocked);break;}
  if(!live){
   struct hfs_process *process=hfs_process_find(s,pid);assert(process&&process->exit_unit);
   atomic_store(&process->exited,1);
   hfs_cleanup_reserve_put(process->exit_unit);process->exit_unit=NULL;
   /* Answered while both families name the process: the record stays. */
   bool released=hfs_process_exit_answered(s,process);assert(!released&&process->answered);
  }
  err=hfs_view_retire(s);
  assert(err==0||err==-EAGAIN);
  err=0;sets++;
 }
 struct hfs_view_family *family;struct hfs_process *process;
 mutex_lock(&s->lock);
 list_for_each_entry(family,&s->view_families,list)families++;
 list_for_each_entry(process,&s->processes,list){processes++;places+=process->family_places;}
 mutex_unlock(&s->lock);
 char reply[320];int length=snprintf(reply,sizeof(reply),
  "{\"sets\":%u,\"err\":%d,\"families\":%u,\"processes\":%u,\"held\":%u,\"places\":%u,\"live_families\":%u,\"slots\":%u,\"control_slots\":%u}",
  sets,err,families,processes,s->nr_view_families,places,s->enrollment.live_families,
  hfs_controlled_nr_credits-hfs_controlled_nr_control_credits,hfs_controlled_nr_control_credits);
 done(id,0,reply,length);return true;
}
