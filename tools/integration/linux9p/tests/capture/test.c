// SPDX-License-Identifier: GPL-2.0-only
/* Actual capture/family code; kernel credentials and source mapper are fixtures. */
#include "compat.h"
unsigned int hfs_test_alloc_call,hfs_test_alloc_fail;
size_t hfs_test_last_allocation_size;
#include "production.c"
static atomic_int credits,reserves,deny_credit;
static int reserve(struct hfs_session *s,u64 bytes,bool control,void **out)
{
 (void)s;(void)control;assert(!spin_depth && bytes);
 if(atomic_load(&deny_credit))return -ENOSPC;
 *out=malloc(sizeof(u64));assert(*out);*(u64 *)*out=bytes;
 atomic_fetch_add(&credits,1);atomic_fetch_add(&reserves,1);return 0;
}
static void unreserve(struct hfs_session *s,void *credit)
{ (void)s;assert(!spin_depth && credit);free(credit);assert(atomic_fetch_sub(&credits,1)>0); }
/* rv4: when set, the mapper ends the calling task's thread group (live 0).
 * It runs between hfs_capture_owned's two exiting-group checks, so the
 * capture passes the first and must be refused by the second. */
static atomic_int *map_ends_group;
static int map(struct hfs_session *s,const struct cred *c,struct user_namespace *mnt,uuid_t *id,u8 *hash)
{
 (void)s;assert(!spin_depth && c==current_cred());
 if(map_ends_group)atomic_store(map_ends_group,0);
 memset(id,0,sizeof(*id));id->b[0]=(u8)c->namespace_id;
 memset(hash,c->idmap_id,32);hash[31]^=(u8)mnt->number;
 return c->map_error;
}
static struct hfs_provider provider={map,reserve,unreserve};
static struct group_info groups={.ngroups=3,.gid={2001,7,1002}};
static struct cred base={.fsuid=1001,.fsgid=1002,.group_info=&groups,.refs=ATOMIC_VAR_INIT(1),.namespace_id=1,.idmap_id=2};
static struct pid pid={.refs=ATOMIC_VAR_INIT(1),.number=17};
static struct task_struct task={.pid=&pid,.cred=&base,.real=&base};
static struct hfs_cred *capture(struct hfs_session *s,const struct cred *native)
{
 struct hfs_cred *out=NULL;test_current=&task;task.cred=task.real=native;
 assert(!hfs_capture(s,&init_user_ns,&out) && out);return out;
}
static void clean(struct hfs_session *s)
{
 struct hfs_process *p,*next;
 hfs_view_tickets_destroy(s);
 list_for_each_entry_safe(p,next,&s->processes,list) {
  list_del(&p->list);hfs_cred_free(p->last);put_pid(p->pid);hfs_cleanup_reserve_put(p->exit_unit);unreserve(s,p->reservation);free(p);
 }
}
static void init(struct hfs_session *s)
{
 memset(s,0,sizeof(*s));s->provider=&provider;s->bridge_minor=1;
 mutex_init(&s->lock);spin_lock_init(&s->processes_lock);
 INIT_LIST_HEAD(&s->processes);INIT_LIST_HEAD(&s->view_tickets);INIT_LIST_HEAD(&s->view_families);
 s->enrollment.nonce.b[0]=1;s->enrollment.view_control_nonce.b[0]=2;
}
struct concurrent {struct hfs_session *s;struct pid *pid;const struct cred *native;u64 revision;struct hfs_cred *snapshot;};
static void *thread(void *arg)
{
 struct concurrent *a=arg;struct task_struct local={.pid=a->pid,.cred=a->native,.real=a->native};
 test_current=&local;
 for(int i=0;i<100;i++) {
  struct hfs_cred *out=NULL;assert(!hfs_capture(a->s,&init_user_ns,&out));
  assert(out->uid==a->native->fsuid && out->ngroups==3);
  if(!a->revision)a->revision=out->revision;else assert(a->revision==out->revision);
  hfs_cred_free(out);
 }
 return NULL;
}
static void *thread_once(void *arg)
{
 struct concurrent *a=arg;struct task_struct local={.pid=a->pid,.cred=a->native,.real=a->native};
 test_current=&local;
 assert(!hfs_capture(a->s,&init_user_ns,&a->snapshot));
 return NULL;
}
/* ct4: hfs_view_families_reap, the release of idle families of gone
 * processes. The caller holds session->retirement in production; this
 * fixture has no retirement round, so the calls below stand in for one. */
static struct hfs_cred *capture_pid(struct hfs_session *s,struct pid *p)
{
 struct task_struct local={.pid=p,.cred=&base,.real=&base};struct hfs_cred *out=NULL;
 test_current=&local;assert(!hfs_capture(s,&init_user_ns,&out) && out);test_current=&task;return out;
}
static unsigned families(struct hfs_session *s)
{
 unsigned n=0;struct hfs_view_family *f;
 mutex_lock(&s->lock);list_for_each_entry(f,&s->view_families,list)n++;mutex_unlock(&s->lock);return n;
}
static void gone(struct hfs_session *s,struct pid *p) { atomic_store(&hfs_process_find(s,p)->exited,1); }
struct reap_race {struct hfs_session *s;struct hfs_cred *cred;};
static void *reap_user(void *arg)
{
 struct reap_race *r=arg;
 for(int i=0;i<2000;i++) {
  struct hfs_view_ticket *ticket;assert(!hfs_view_ticket_prepare(r->s,r->cred,i&1,&ticket));
  /* The family must stay while this ticket names it (ASan: no use after free). */
  assert(ticket->family->credentials.len && ticket->family->credentials.data[0]=='{' && ticket->family->prepared);
  sched_yield();assert(ticket->family->credentials.data[0]=='{');hfs_view_ticket_put(ticket);
 }
 return NULL;
}
static void *reap_round(void *arg)
{
 struct reap_race *r=arg;for(int i=0;i<2000;i++){hfs_view_families_reap(r->s);sched_yield();}
 return NULL;
}
static void ct4_families(void)
{
 struct hfs_session s;init(&s);
 struct pid a={.refs=ATOMIC_VAR_INIT(1),.number=31},b={.refs=ATOMIC_VAR_INIT(1),.number=32};
 struct hfs_cred *ca=capture_pid(&s,&a),*cb=capture_pid(&s,&b);
 struct hfs_view_ticket *ta,*tac,*tb;
 assert(!hfs_view_ticket_prepare(&s,ca,false,&ta) && !hfs_view_ticket_prepare(&s,ca,true,&tac) && !hfs_view_ticket_prepare(&s,cb,false,&tb));
 struct hfs_view_family *fa=ta->family,*fac=tac->family,*fb=tb->family;
 assert(families(&s)==3 && s.nr_view_families==3 && uuid_equal(&fa->process,&ca->process) && !uuid_equal(&fa->process,&fb->process));
 /* Live processes: nothing is released, with or without tickets. */
 assert(!hfs_view_families_reap(&s) && families(&s)==3);
 /* A gone process's families stay while a ticket names them. */
 gone(&s,&a);assert(!hfs_view_families_reap(&s) && families(&s)==3);
 /* Fixture counters, as answered and retired tickets leave them. */
 fa->next=6;fa->floor=5;fac->next=3;fac->floor=1;
 /* The ticket alone keeps its family, whatever the counters say (a granted
  * ticket held by a lease has no prepared number). */
 u64 prepared=fa->prepared;fa->prepared=0;
 assert(!hfs_view_families_reap(&s) && families(&s)==3);fa->prepared=prepared;
 int before=atomic_load(&credits);
 hfs_view_ticket_put(ta);
 assert(hfs_view_families_reap(&s)==1 && families(&s)==2 && atomic_load(&credits)==before-2); /* ticket + family */
 /* Its other family has a number the floor has not passed: kept. */
 hfs_view_ticket_put(tac);assert(!hfs_view_families_reap(&s) && families(&s)==2);
 fac->floor=2;
 /* ... and a retirement cut or an initial admission in flight keeps it. */
 fac->retirement_cut=(void *)1;assert(!hfs_view_families_reap(&s));fac->retirement_cut=NULL;
 fac->initial=(void *)1;assert(!hfs_view_families_reap(&s));fac->initial=NULL;
 fac->prepared=1;assert(!hfs_view_families_reap(&s));fac->prepared=0;
 assert(hfs_view_families_reap(&s)==1 && families(&s)==1);
 /* A live process keeps its idle family and continues its numbers. */
 fb->next=9;fb->floor=8;hfs_view_ticket_put(tb);
 assert(!hfs_view_families_reap(&s) && families(&s)==1);
 assert(!hfs_view_ticket_prepare(&s,cb,false,&tb) && tb->family==fb && fb->next==9 && fb->floor==8);hfs_view_ticket_put(tb);
 /* A process with no record is unknown, not gone: its family is kept. */
 struct hfs_process *pb=hfs_process_find(&s,&b);
 list_del(&pb->list);assert(!hfs_view_families_reap(&s) && families(&s)==1);list_add_tail(&pb->list,&s.processes);
 /* A record outlives its families: one whose PROCESS_EXIT was answered
  * while a family named it (hfs_process_exit_work marks it) is released by
  * the reap with that family, with its pid reference and its credit. */
 assert(hfs_view_families_name(&s,&cb->process) && !hfs_view_families_name(&s,&ca->process));
 gone(&s,&b);pb->answered=true;hfs_cleanup_reserve_put(pb->exit_unit);pb->exit_unit=NULL;
 unsigned records=s.nr_processes;before=atomic_load(&credits);
 assert(hfs_view_families_reap(&s)==1 && !families(&s) && !hfs_process_find(&s,&b) && s.nr_processes==records-1);
 assert(atomic_load(&credits)==before-2 && atomic_load(&b.refs)==1); /* family + record */
 /* ... but only with the last family that names it, and an exited record
  * whose PROCESS_EXIT is not answered yet stays for hfs_process_exit_work. */
 struct pid d={.refs=ATOMIC_VAR_INIT(1),.number=34};struct hfs_cred *cd=capture_pid(&s,&d);struct hfs_view_ticket *td,*tdc;
 assert(!hfs_view_ticket_prepare(&s,cd,false,&td) && !hfs_view_ticket_prepare(&s,cd,true,&tdc));
 struct hfs_process *pd=hfs_process_find(&s,&d);gone(&s,&d);
 hfs_view_ticket_put(td);assert(hfs_view_families_reap(&s)==1 && families(&s)==1 && hfs_process_find(&s,&d)==pd);
 hfs_view_ticket_put(tdc);assert(hfs_view_families_reap(&s)==1 && !families(&s) && hfs_process_find(&s,&d)==pd && !pd->answered);
 hfs_cred_free(cd);
 /* The bound counts families ever created: released ones keep their place. */
 assert(s.nr_view_families==5);
 /* A released set used again gets a new family (the host would refuse its
  * restarted numbers; production never prepares one, see the reap). */
 assert(!hfs_view_ticket_prepare(&s,ca,false,&ta) && ta->family->next==1 && s.nr_view_families==6);
 /* Last put against a lookup: a round never frees a family a ticket names. */
 hfs_view_ticket_put(ta);
 struct reap_race race={&s,ca};pthread_t user,round;
 assert(!pthread_create(&user,NULL,reap_user,&race) && !pthread_create(&round,NULL,reap_round,&race));
 assert(!pthread_join(user,NULL) && !pthread_join(round,NULL));
 hfs_view_families_reap(&s);assert(!families(&s) && !s.nr_view_tickets);
 /* The 4096th family is the last: a new set is then refused, charging nothing. */
 s.nr_view_families=HFS_VIEW_FAMILIES_MAX;before=atomic_load(&credits);
 assert(hfs_view_ticket_prepare(&s,ca,false,&ta)==-ENOSPC && !ta && atomic_load(&credits)==before && !families(&s));
 /* A task whose thread group is exiting gets no snapshot and no record. */
 struct pid c={.refs=ATOMIC_VAR_INIT(1),.number=33};struct signal_struct signal={.live=ATOMIC_VAR_INIT(0)};
 struct task_struct dying={.flags=PF_EXITING,.pid=&c,.cred=&base,.real=&base,.signal=&signal};struct hfs_cred *out=(void *)1;
 unsigned processes=s.nr_processes;test_current=&dying;
 assert(hfs_capture(&s,&init_user_ns,&out)==-ESTALE && !out && s.nr_processes==processes && atomic_load(&c.refs)==1);
 /* Another thread of the group still lives: captured as before. */
 atomic_store(&signal.live,1);assert(!hfs_capture(&s,&init_user_ns,&out) && out && s.nr_processes==processes+1);
 /* rv4, the second check: the last other thread ends after this task passed
  * the first check (the mapper runs between the two). No record is
  * published, and the candidate's credit, exit unit and pid return. */
 struct pid late_pid={.refs=ATOMIC_VAR_INIT(1),.number=35};struct signal_struct late={.live=ATOMIC_VAR_INIT(1)};
 struct task_struct racing={.flags=PF_EXITING,.pid=&late_pid,.cred=&base,.real=&base,.signal=&late};struct hfs_cred *none=(void *)1;
 processes=s.nr_processes;before=atomic_load(&credits);int units=atomic_load(&test_units);
 test_current=&racing;map_ends_group=&late.live;
 assert(hfs_capture(&s,&init_user_ns,&none)==-ESTALE && !none && !atomic_load(&late.live));map_ends_group=NULL;
 assert(s.nr_processes==processes && atomic_load(&credits)==before && atomic_load(&test_units)==units && atomic_load(&late_pid.refs)==1);
 test_current=&task;hfs_cred_free(out);hfs_cred_free(ca);hfs_cred_free(cb);clean(&s);
 assert(!atomic_load(&credits) && !atomic_load(&test_units) && atomic_load(&a.refs)==1 && atomic_load(&b.refs)==1 && atomic_load(&c.refs)==1 && atomic_load(&base.refs)==1);
}
/* rx4 (vv4 step S4, design 3.7): live counting. With a signed LiveFamilies
 * (enrollment.live_families) session->nr_view_families counts the places
 * held, each recorded on its process's record (family_places), and a
 * record's places come back when the record is released, at ct4's two
 * release points. live_set is one process taking a lease's two families
 * and giving the tickets back as answered and retired ones leave them. */
static int live_set(struct hfs_session *s,struct pid *p,struct hfs_cred **cred)
{
 struct hfs_view_ticket *acquire=NULL,*release=NULL;*cred=capture_pid(s,p);
 int err=hfs_view_ticket_prepare(s,*cred,false,&acquire);
 if(!err)err=hfs_view_ticket_prepare(s,*cred,true,&release);
 if(acquire){acquire->family->next=2;acquire->family->floor=1;}
 if(release){release->family->next=2;release->family->floor=1;}
 hfs_view_ticket_put(release);hfs_view_ticket_put(acquire);
 return err;
}
/* The bound: live_families places, refused with legacy's errno, nothing
 * charged; a refused set's process holds no place. */
static void rx4_live_bound(void)
{
 struct hfs_session s;init(&s);s.enrollment.live_families=4;
 struct pid p[3]={{.refs=ATOMIC_VAR_INIT(1),.number=41},{.refs=ATOMIC_VAR_INIT(1),.number=42},{.refs=ATOMIC_VAR_INIT(1),.number=43}};
 struct hfs_cred *c[3];struct hfs_view_ticket *ticket=(void *)1;
 assert(!live_set(&s,&p[0],&c[0]) && !live_set(&s,&p[1],&c[1]) && families(&s)==4 && s.nr_view_families==4);
 /* L + 1 live families: the fifth is refused locally. */
 c[2]=capture_pid(&s,&p[2]);int before=atomic_load(&credits);
 assert(hfs_view_ticket_prepare(&s,c[2],false,&ticket)==-ENOSPC && !ticket && atomic_load(&credits)==before);
 assert(hfs_view_ticket_prepare(&s,c[2],true,&ticket)==-ENOSPC && !ticket && atomic_load(&credits)==before);
 assert(families(&s)==4 && s.nr_view_families==4);
 /* An existing family is not a new place: its process still gets tickets. */
 assert(!hfs_view_ticket_prepare(&s,c[0],false,&ticket) && ticket->family->next==2 && s.nr_view_families==4);hfs_view_ticket_put(ticket);
 for(int i=0;i<3;i++)hfs_cred_free(c[i]);
 clean(&s);assert(!atomic_load(&credits) && !atomic_load(&test_units));
}
/* The exit hook's mark and the answered PROCESS_EXIT's unit, as ct4_families. */
static struct hfs_process *exited(struct hfs_session *s,struct pid *p)
{
 struct hfs_process *process=hfs_process_find(s,p);assert(process);
 atomic_store(&process->exited,1);hfs_cleanup_reserve_put(process->exit_unit);process->exit_unit=NULL;return process;
}
/* One set through its whole life; the PROCESS_EXIT answer comes before the
 * round that releases its families (reap_first false) or after it. Either
 * way both places return exactly when the record is released, not before. */
static void live_life(struct hfs_session *s,struct pid *p,bool reap_first,unsigned held)
{
 struct hfs_cred *cred;assert(!live_set(s,p,&cred));hfs_cred_free(cred);
 struct hfs_process *process=exited(s,p);unsigned records=s->nr_processes;
 assert(process->family_places==2 && s->nr_view_families==held+2);
 if(reap_first){
  /* Families released, PROCESS_EXIT not answered: the places stay. */
  assert(hfs_view_families_reap(s)==2 && hfs_process_find(s,p)==process && process->family_places==2 && s->nr_view_families==held+2);
  /* Answered, no family names the process: record and places go. */
  assert(hfs_process_exit_answered(s,process) && !hfs_process_find(s,p) && s->nr_processes==records-1 && s->nr_view_families==held);
  hfs_process_free(s,process);
 }else{
  /* Answered while families name the process: record and places stay. */
  assert(!hfs_process_exit_answered(s,process) && process->answered && hfs_process_find(s,p)==process && s->nr_view_families==held+2);
  /* The round releases the families and, with the last, the record. */
  assert(hfs_view_families_reap(s)==2 && !hfs_process_find(s,p) && s->nr_processes==records-1 && s->nr_view_families==held);
 }
}
/* Places come back: more than live_families sets run one after another,
 * also beside a live set, and the bound holds again as soon as they stay. */
static void rx4_live_places(void)
{
 struct hfs_session s;init(&s);s.enrollment.live_families=4;
 static struct pid p[16];struct hfs_cred *live,*c;struct hfs_view_ticket *ticket=(void *)1;
 for(int i=0;i<16;i++){atomic_init(&p[i].refs,1);p[i].number=60+i;}
 for(int i=0;i<6;i++)live_life(&s,&p[i],i&1,0);
 assert(!live_set(&s,&p[6],&live) && s.nr_view_families==2);
 for(int i=7;i<13;i++)live_life(&s,&p[i],i&1,2);
 assert(families(&s)==2 && s.nr_processes==1);
 /* A released family alone returns nothing: of a set whose first family
  * was released and whose record is not answered, both places are held. */
 assert(!live_set(&s,&p[13],&c));hfs_cred_free(c);struct hfs_process *half=exited(&s,&p[13]);
 assert(hfs_view_families_reap(&s)==2 && s.nr_view_families==4 && half->family_places==2);
 c=capture_pid(&s,&p[14]);
 assert(hfs_view_ticket_prepare(&s,c,false,&ticket)==-ENOSPC && !ticket && !hfs_process_find(&s,&p[14])->family_places);
 assert(hfs_process_exit_answered(&s,half) && s.nr_view_families==2);hfs_process_free(&s,half);
 /* A family whose process has no record takes a place that never returns:
  * not when the family is released, not when a record of that id goes. */
 struct hfs_process *record=hfs_process_find(&s,&p[14]);list_del(&record->list);
 assert(!hfs_view_ticket_prepare(&s,c,false,&ticket) && s.nr_view_families==3 && !record->family_places);
 ticket->family->next=2;ticket->family->floor=1;hfs_view_ticket_put(ticket);hfs_cred_free(c);
 list_add_tail(&record->list,&s.processes);exited(&s,&p[14]);
 assert(!hfs_process_exit_answered(&s,record) && hfs_view_families_reap(&s)==1 && !hfs_process_find(&s,&p[14]) && s.nr_view_families==3);
 /* So one place is left beside the live set's two: the next set gets its
  * acquisition family and is refused its release family. */
 c=capture_pid(&s,&p[15]);
 assert(!hfs_view_ticket_prepare(&s,c,false,&ticket) && s.nr_view_families==4 && hfs_process_find(&s,&p[15])->family_places==1);
 hfs_view_ticket_put(ticket);ticket=(void *)1;
 assert(hfs_view_ticket_prepare(&s,c,true,&ticket)==-ENOSPC && !ticket);
 hfs_cred_free(c);hfs_cred_free(live);clean(&s);
 assert(!atomic_load(&credits) && !atomic_load(&test_units));
 for(int i=0;i<16;i++)assert(atomic_load(&p[i].refs)==1);
}
/* Legacy mode (no LiveFamilies) is unchanged: the same lives return no
 * place, the records carry none, and ct4_families' lifetime bound stands. */
static void rx4_legacy_places(void)
{
 struct hfs_session s;init(&s);
 struct pid p[2]={{.refs=ATOMIC_VAR_INIT(1),.number=81},{.refs=ATOMIC_VAR_INIT(1),.number=82}};
 for(int i=0;i<2;i++){
  struct hfs_cred *cred;assert(!live_set(&s,&p[i],&cred));hfs_cred_free(cred);
  struct hfs_process *process=exited(&s,&p[i]);assert(!process->family_places && s.nr_view_families==2*i+2);
  if(i){assert(hfs_view_families_reap(&s)==2 && hfs_process_exit_answered(&s,process));hfs_process_free(&s,process);}
  else assert(!hfs_process_exit_answered(&s,process) && hfs_view_families_reap(&s)==2);
  assert(!hfs_process_find(&s,&p[i]) && !families(&s) && s.nr_view_families==2*i+2);
 }
 clean(&s);assert(!atomic_load(&credits) && !atomic_load(&test_units));
}
int main(void)
{
 rx4_live_bound();rx4_live_places();rx4_legacy_places();
 struct hfs_session s;init(&s);struct hfs_cred *old=capture(&s,&base);
 assert(old->revision==1 && s.nr_processes==1);
 struct hfs_process *process=hfs_process_find(&s,&pid);assert(process && process->last!=old);
 assert(*(u64 *)process->reservation==sizeof(*process)+sizeof(*old)+sizeof(struct cred)+sizeof(struct group_info)+HFS_GROUPS_MAX*sizeof(kgid_t)+sizeof(struct pid)+sizeof(struct user_namespace));
 struct hfs_view_ticket *historic;assert(!hfs_view_ticket_prepare(&s,old,false,&historic));
 struct hfs_view_family *family=historic->family;
 /* Fixture existing monotone floor/counter; this is not a retirement proof. */
 family->next=6;family->floor=5;
 for(int i=0;i<4100;i++) {
  struct hfs_cred *out=capture(&s,&base);struct hfs_view_ticket *ticket;
  assert(out->revision==1 && out->native==&base);
  assert(!hfs_view_ticket_prepare(&s,out,false,&ticket));assert(ticket->family==family);
  assert(family->next==6 && family->floor==5);hfs_view_ticket_put(ticket);
  assert(!hfs_view_ticket_prepare(&s,out,true,&ticket));hfs_view_ticket_put(ticket);
  hfs_cred_free(out);
 }
 assert(s.nr_view_families==2 && s.nr_view_tickets==1 && process->revision==1);
 /* Unchanged captures need no additional cached-process credit. */
 atomic_store(&deny_credit,1);struct hfs_cred *out=capture(&s,&base);hfs_cred_free(out);atomic_store(&deny_credit,0);
 struct cred equivalent=base;atomic_init(&equivalent.refs,1);
 struct group_info reordered={.ngroups=4,.gid={1002,2001,7,7}};equivalent.group_info=&reordered;
 out=capture(&s,&equivalent);assert(out->revision==1);hfs_cred_free(out);
 struct group_info changed=groups;changed.gid[0]=2002;
 struct cred other=base;atomic_init(&other.refs,1);other.group_info=&changed;
 out=capture(&s,&other);assert(out->revision==2);hfs_cred_free(out);
 out=capture(&s,&base);assert(out->revision==3);hfs_cred_free(out); /* A->B->A */
 other.group_info=&groups;other.fsuid=12001;
 out=capture(&s,&other);assert(out->revision==4);hfs_cred_free(out);
 other.fsgid=53000;out=capture(&s,&other);assert(out->revision==5);hfs_cred_free(out);
 other.namespace_id=2;out=capture(&s,&other);assert(out->revision==6);hfs_cred_free(out);
 other.idmap_id=3;out=capture(&s,&other);assert(out->revision==7);hfs_cred_free(out);
 init_user_ns.number=1;out=capture(&s,&other);assert(out->revision==8);hfs_cred_free(out);
 assert(old->revision==1 && old->uid==1001 && old->groups[2]==2001 && old->native==&base);
 struct hfs_buf expected;assert(!hfs_buf_init(&expected,16384));hfs_cred_write(&expected,old);
 assert(expected.len==family->credentials.len && !memcmp(expected.data,family->credentials.data,expected.len));hfs_buf_free(&expected);
 other.map_error=-EACCES;out=(void *)1;assert(hfs_capture(&s,&init_user_ns,&out)==-EACCES && !out && process->revision==8);other.map_error=0;
 other.namespace_id=0;assert(hfs_capture(&s,&init_user_ns,&out)==-EACCES && process->revision==8);other.namespace_id=2;
 struct group_info excessive={.ngroups=1025};other.group_info=&excessive;
 assert(hfs_capture(&s,&init_user_ns,&out)==-E2BIG && process->revision==8);other.group_info=&groups;
 task.flags=PF_KTHREAD;assert(hfs_capture(&s,&init_user_ns,&out)==-EACCES);task.flags=0;
 task.real=&base;assert(hfs_capture(&s,&init_user_ns,&out)==-EACCES);task.real=&other;
 other.fsuid=U32_MAX;assert(hfs_capture(&s,&init_user_ns,&out)==-EOVERFLOW && process->revision==8);other.fsuid=12001;
 for(int n=1;n<=2;n++) {
  atomic_store(&capture_fail_at,atomic_load(&capture_allocations)+n);
  assert(hfs_capture(&s,&init_user_ns,&out)==-ENOMEM && !out && process->revision==8);
  atomic_store(&capture_fail_at,0);
 }
 /* Concurrent equal captures linearize to one epoch, with no extra cache. */
 pthread_t threads[8];struct concurrent args[8];
 for(int i=0;i<8;i++) {args[i]=(struct concurrent){&s,&pid,&other,0,NULL};assert(!pthread_create(&threads[i],NULL,thread,&args[i]));}
 for(int i=0;i<8;i++) {assert(!pthread_join(threads[i],NULL));assert(args[i].revision==8);}
 process->revision=process->last->revision=U64_MAX;
 out=capture(&s,&other);assert(out->revision==U64_MAX);hfs_cred_free(out);
 other.fsuid++;assert(hfs_capture(&s,&init_user_ns,&out)==-EOVERFLOW && !out);other.fsuid--;
 hfs_view_ticket_put(historic);hfs_cred_free(old);clean(&s);
 assert(!atomic_load(&credits) && atomic_load(&base.refs)==1 && atomic_load(&other.refs)==1 && atomic_load(&equivalent.refs)==1 && atomic_load(&pid.refs)==1);
 /* New-process concurrent admission races retain one credited cache. */
 init(&s);init_user_ns.number=0;
 for(int i=0;i<8;i++) {args[i]=(struct concurrent){&s,&pid,&base,0,NULL};assert(!pthread_create(&threads[i],NULL,thread,&args[i]));}
 for(int i=0;i<8;i++) {assert(!pthread_join(threads[i],NULL));assert(args[i].revision==1);}
 assert(s.nr_processes==1 && atomic_load(&credits)==1);
 /* et4 (P8): every losing candidate returned its unit; the record keeps one. */
 assert(atomic_load(&test_units)==1&&hfs_process_find(&s,&pid)->exit_unit);
 args[0]=(struct concurrent){&s,&pid,&base,0,NULL};args[1]=(struct concurrent){&s,&pid,&other,0,NULL};
 for(int i=0;i<2;i++)assert(!pthread_create(&threads[i],NULL,thread_once,&args[i]));
 for(int i=0;i<2;i++)assert(!pthread_join(threads[i],NULL));
 assert(args[0].snapshot->revision!=args[1].snapshot->revision);
 assert(args[0].snapshot->uid==1001 && args[1].snapshot->uid==12001);
 assert(args[0].snapshot->groups[2]==2001 && args[1].snapshot->gid==53000);
 hfs_cred_free(args[0].snapshot);hfs_cred_free(args[1].snapshot);
 clean(&s);
 init(&s);test_current=&task;task.cred=task.real=&base;atomic_store(&deny_credit,1);
 assert(hfs_capture(&s,&init_user_ns,&out)==-ENOSPC && !out && !s.nr_processes);atomic_store(&deny_credit,0);
 assert(!atomic_load(&credits) && atomic_load(&base.refs)==1 && atomic_load(&pid.refs)==1);
 /* et4 (G1): a new process whose PROCESS_EXIT unit does not fit is refused
  * with ENOSPC, nothing published and its record credit returned. */
 atomic_store(&test_deny_unit,true);
 assert(hfs_capture(&s,&init_user_ns,&out)==-ENOSPC && !out && !s.nr_processes);atomic_store(&test_deny_unit,false);
 assert(!atomic_load(&credits) && !atomic_load(&test_units) && atomic_load(&pid.refs)==1);
 /* A process already recorded needs no unit for its later captures. */
 out=capture(&s,&base);hfs_cred_free(out);atomic_store(&test_deny_unit,true);
 out=capture(&s,&base);hfs_cred_free(out);atomic_store(&test_deny_unit,false);
 assert(atomic_load(&test_units)==1);clean(&s);assert(!atomic_load(&test_units)&&!atomic_load(&credits));
 ct4_families();
 puts("PASS: actual stable capture4100 repeats+ticket families, numeric/group/namespace/idmap changes, A-B-A, immutable historical grants, concurrent captures, credits/refs/errors, ct4 family release (gone/live/held/unretired/racing, session bound, exiting group), rx4 live family places (bound, return at both record releases, no record, legacy unchanged); no running-kernel identity proof");
 return 0;
}
