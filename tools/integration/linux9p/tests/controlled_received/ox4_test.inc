/* SPDX-License-Identifier: GPL-2.0-only */
/* ox4 (step S1 of docs/design/vv4-family-retirement.md): credential sets as
 * real guest processes, end to end with the real host.
 *
 * ct4's FAMILY_SETS (ct4_test.inc) emulates its sets: it sends neither their
 * VIEW_ACQUIREs nor their PROCESS_EXITs, because the rig's host admitted only
 * the credentials it was started with. The host's attestor now also admits
 * process ids the test announces (sourceRig.admitProcesses), and
 * hfs_capture_owned takes a new record's id from uuid_gen, which consumer.c
 * already shims (primitive_process_uuid). So a new pid captured under an
 * announced id is a process whose every exchange the host admits.
 *
 * PROCESS_START <n> <uuid>: process n, a new pid, is captured under uuid by
 *   the actual hfs_capture and takes one DOMAIN READ lease by the actual
 *   hfs_lease_acquire: a real VIEW_ACQUIRE with its credentials, which
 *   creates its two families on both sides. The lease becomes the fixture's
 *   f->lease, so RELEASE_START, PHASE and RELEASE_DONE release it through a
 *   recall like any other; its VIEW_RELEASE carries the process's
 *   credentials (the lease stores its issuer). Reply: the captured
 *   credentials, as sent to the host.
 * PROCESS_EXIT <n>: the exit hook's mark (hfs_process_exit) and the work it
 *   queues, the actual hfs_process_exit_work: a real PROCESS_EXIT CALL with
 *   the process's credentials. -EHOSTDOWN if it blocked the session.
 * PROCESS_STATE <n>: what the session keeps of process n: its record and the
 *   record's marks, and how many families name it.
 *
 * The view retirement rounds are the existing FAMILY_ROUND (ct4_test.inc) and
 * the claim retirement the existing RETIRE; both send what the cleanup worker
 * sends, with the credentials of the family or request.
 */
struct ox4_process { struct pid pid; uuid_t id; bool started; };
static struct ox4_process ox4_processes[64];

/* The process of a command's "<n>"; *rest is the text after it. */
static struct ox4_process *ox4_process(const char *tail,const char **rest) {
 unsigned n;int used=0;
 assert(sscanf(tail,"%u %n",&n,&used)==1&&n<ARRAY_SIZE(ox4_processes));
 if(rest)*rest=tail+used;
 return &ox4_processes[n];
}

/* Families of the session that name process id (acquisition and control). */
static unsigned ox4_families(struct hfs_session *s,const uuid_t *id) {
 struct hfs_view_family *family;unsigned count=0;
 mutex_lock(&s->lock);
 list_for_each_entry(family,&s->view_families,list)if(uuid_equal(&family->process,id))count++;
 mutex_unlock(&s->lock);
 return count;
}

/* Captures p as a new process under the id in text and takes its lease. */
static int ox4_start(struct fixture_session *f,struct ox4_process *p,const char *text,struct hfs_buf *sent) {
 struct hfs_session *s=f->session;struct hfs_cred *cred=NULL;struct hfs_lease *lease=NULL;
 struct pid *saved=primitive_current_task.pid;struct hfs_json *json=NULL;char object[64];
 assert(!p->started&&!f->lease&&s->view);
 int length=snprintf(object,sizeof(object),"{\"process\":\"%s\"}",text);
 assert(length>0&&(size_t)length<sizeof(object)&&!hfs_json_parse(object,length,&json));
 assert(!hfs_uuid(json,hfs_json_field(json,0,"process"),&p->id));hfs_json_free(json);
 p->pid=(struct pid){.number=7000+(int)(p-ox4_processes),.refs=1};p->started=true;
 primitive_current_task.pid=&p->pid;
 primitive_process_uuid=p->id;primitive_process_uuid_pending=true;
 int err=hfs_capture(s,&init_user_ns,&cred);
 /* A capture refused before its record leaves the id unused. */
 assert(err||(!primitive_process_uuid_pending&&uuid_equal(&cred->process,&p->id)&&cred->revision==1));
 primitive_process_uuid_pending=false;
 if(!err){hfs_cred_write(sent,cred);assert(!sent->error);}
 if(!err)err=hfs_lease_acquire(s,cred,NULL,NULL,0,false,NULL,&lease);
 if(!err)err=hfs_view_bind_initial(s->view,lease);
 primitive_current_task.pid=saved;
 /* The lease copied its issuer; the families hold the process id. */
 hfs_cred_free(cred);
 if(err)hfs_lease_free(lease);else f->lease=lease;
 return err;
}

/* The exit hook's mark, then the work the hook queues. */
static int ox4_exit(struct hfs_session *s,struct ox4_process *p) {
 struct hfs_process *process=hfs_process_find(s,&p->pid);
 assert(p->started&&process&&uuid_equal(&process->id,&p->id)&&process->exit_unit);
 assert(!atomic_load(&process->exited));atomic_store(&process->exited,1);
 /* May free the record: nothing reads it afterwards. */
 hfs_process_exit_work(&process->exit_work);
 return s->blocked?-EHOSTDOWN:0;
}

static bool ox4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 struct hfs_session *s=f->session;const char *rest=NULL;
 if(!strcmp(operation,"PROCESS_START")){
  struct ox4_process *p=ox4_process(tail,&rest);struct hfs_buf sent={0};
  assert(!hfs_buf_init(&sent,16384));
  int err=ox4_start(f,p,rest,&sent);
  done(id,err,err?NULL:sent.data,err?0:sent.len);hfs_buf_free(&sent);return true;
 }
 if(!strcmp(operation,"PROCESS_EXIT")){done(id,ox4_exit(s,ox4_process(tail,NULL)),NULL,0);return true;}
 if(strcmp(operation,"PROCESS_STATE"))return false;
 struct ox4_process *p=ox4_process(tail,NULL);assert(p->started);
 struct hfs_process *process=hfs_process_find(s,&p->pid);
 char reply[160];int length=snprintf(reply,sizeof(reply),
  "{\"record\":%s,\"exited\":%s,\"answered\":%s,\"exit_unit\":%s,\"families\":%u,\"blocked\":%s}",
  process?"true":"false",process&&atomic_load(&process->exited)?"true":"false",
  process&&process->answered?"true":"false",process&&process->exit_unit?"true":"false",
  ox4_families(s,&p->id),s->blocked?"true":"false");
 done(id,0,reply,length);return true;
}
