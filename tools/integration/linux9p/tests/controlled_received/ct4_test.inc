/* ct4: view families of credential sets used one after another, on the
 * actual capture, ticket and retirement-round code with the real 0005
 * ledger.
 *
 * FAMILY_SETS <n> <live>: n new processes, one at a time. Each
 *   - is captured (its record: one control slot credit, and the 7 ordinary
 *     slots and the window slot of its PROCESS_EXIT unit);
 *   - prepares the two tickets of a lease, an acquisition and a release
 *     ticket, which creates its two families (one ordinary and one control
 *     slot credit) besides the tickets' own charges;
 *   - gives both tickets back. No VIEW_ACQUIRE is sent: the families'
 *     counters are set as one answered and retired ticket leaves them
 *     (next 2, floor 1), so they are idle families with a history;
 *   - with live 0, exits: the exit hook's mark (hfs_process_exit), and its
 *     PROCESS_EXIT unit returned as the request of an answered PROCESS_EXIT
 *     returns it. The PROCESS_EXIT itself is not sent: this rig's host
 *     admits only the credentials it was started with, and a new process
 *     has new ones. So the record stays here, as after an unanswered exit;
 *     its release is tested with the fixture's own process
 *     (CLEANUP_CALLER PROCESS_EXIT, which the host answers);
 *   - ends with the actual hfs_view_retire round, as the cleanup worker
 *     runs one after each release.
 * It stops at the first refusal, which must be clean (no block), and replies
 * how many sets ran, the refusal, how many of the rounds returned 0, the
 * session's families (held, and ever created) and process records, and both
 * lanes' slots.
 *
 * FAMILY_OWN gives the fixture's own process (whose PROCESS_EXIT the host
 * does answer) one idle acquisition family in the same way and marks the
 * process exited, as the exit hook does before PROCESS_EXIT is sent, and
 * FAMILY_ROUND runs one hfs_view_retire round and replies its result. With
 * CLEANUP_CALLER PROCESS_EXIT between them they show that an answered record
 * stays while a family names its process and goes with that family.
 */
static bool ct4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 if(!strcmp(operation,"FAMILY_OWN")){
  struct hfs_session *s=f->session;struct hfs_view_ticket *ticket=NULL;
  int err=hfs_view_ticket_prepare(s,&f->credential,false,&ticket);
  if(!err){mutex_lock(&s->lock);ticket->family->next=2;ticket->family->floor=1;mutex_unlock(&s->lock);}
  hfs_view_ticket_put(ticket);
  /* The exit hook's mark; CLEANUP_CALLER runs only the hook's work. */
  struct hfs_process *process=hfs_process_find(s,&f->pid);assert(process);atomic_store(&process->exited,1);
  done(id,err,NULL,0);return true;
 }
 if(!strcmp(operation,"FAMILY_ROUND")){
  int err=hfs_view_retire(f->session);assert(!f->session->blocked);done(id,err,NULL,0);return true;
 }
 if(strcmp(operation,"FAMILY_SETS"))return false;
 static struct pid pids[1024];static unsigned nr_pids;
 struct hfs_session *s=f->session;unsigned want=0,live=0,sets=0,families=0,processes=0,released=0;int err=0;
 struct pid *saved=primitive_current_task.pid;
 assert(sscanf(tail,"%u %u",&want,&live)==2);
 while(sets<want){
  struct hfs_cred *cred=NULL;struct hfs_view_ticket *acquire=NULL,*release=NULL;
  assert(nr_pids<ARRAY_SIZE(pids));
  struct pid *pid=&pids[nr_pids++];pid->number=5000+(int)nr_pids;pid->refs=1;
  primitive_current_task.pid=pid;
  err=hfs_capture(s,&init_user_ns,&cred);
  if(!err)err=hfs_view_ticket_prepare(s,cred,false,&acquire);
  if(!err)err=hfs_view_ticket_prepare(s,cred,true,&release);
  if(!err){
   mutex_lock(&s->lock);
   acquire->family->next=release->family->next=2;acquire->family->floor=release->family->floor=1;
   mutex_unlock(&s->lock);
  }
  hfs_view_ticket_put(release);hfs_view_ticket_put(acquire);hfs_cred_free(cred);
  primitive_current_task.pid=saved;
  if(err){assert(!s->blocked);break;}
  if(!live){
   struct hfs_process *process=hfs_process_find(s,pid);assert(process&&process->exit_unit);
   atomic_store(&process->exited,1);
   hfs_cleanup_reserve_put(process->exit_unit);process->exit_unit=NULL;
  }
  err=hfs_view_retire(s);
  /* Nothing is sent: 0 says the round released a family, -EAGAIN none.
   * A refused charge retries only after a 0 (hfs_retire_shared). */
  assert(err==0||err==-EAGAIN);if(!err)released++;
  err=0;sets++;
 }
 struct hfs_view_family *family;struct hfs_process *process;
 mutex_lock(&s->lock);
 list_for_each_entry(family,&s->view_families,list)families++;
 list_for_each_entry(process,&s->processes,list)processes++;
 mutex_unlock(&s->lock);
 char reply[256];int length=snprintf(reply,sizeof(reply),
  "{\"sets\":%u,\"err\":%d,\"released_rounds\":%u,\"families\":%u,\"processes\":%u,\"created\":%u,\"slots\":%u,\"control_slots\":%u}",
  sets,err,released,families,processes,s->nr_view_families,
  hfs_controlled_nr_credits-hfs_controlled_nr_control_credits,hfs_controlled_nr_control_credits);
 done(id,0,reply,length);return true;
}
