/* SPDX-License-Identifier: GPL-2.0-only */
/* at4: PATH tokens of repeated lookups of an inode in use. Included by
 * consumer.c after et4_test.inc, whose inode fixtures (iget5_locked over a
 * small inode cache, et4_inode_final as the last reference's eviction, the
 * view kept aside in et4_view) and the actual hfs_lookup_once, hfs_inode_get
 * and hfs_evict_inode (inode.inc) it reuses.
 *
 * hfs_d_revalidate returns 0, so every walk of a name looks it up again, and
 * each LOOKUP issues a new PATH token. Before at4 every token stayed on its
 * inode's forget chain, holding its prepaid FORGET unit (et4) and claim
 * window slot, until the inode was evicted; a file held open and stat'ed
 * again and again therefore filled the window or the lane. at4 forgets a
 * token other than the inode's own grant (HFS_I(inode)->object) when the
 * dentry carrying it dies: the actual hfs_d_iput (dentry.inc), the VFS's
 * d_iput operation. dentry.inc sets AT4_D_IPUT to 0 when the production code
 * has none; at4_kill then calls plain iput, as the VFS does without a d_iput
 * operation, so the same test is the red-first run on the earlier code.
 *
 * A dentry's death is modelled as __dentry_kill does it: dentry_unlink_inode
 * (d_iput, or iput), the inode's eviction if that was its last reference
 * (et4_inode_final: the VFS evicts inside iput), then the actual
 * hfs_d_release (the dentry lets its grant go). The FORGET work queued
 * meanwhile runs on the harness queue at once, as the session's worker
 * would.
 *
 * Round 2 (the review's alias race): a directory in use keeps its dentry,
 * and a new walk's LOOKUP reaches the actual hfs_lookup, whose
 * d_splice_alias (a fixture below) returns that dentry; the branch then
 * replaces the alias's grant. Readers copy a grant under d_lock with the
 * actual hfs_dcap_write (at4_dcap_write) and send it later, so a replaced
 * token's FORGET must wait for its in-flight copies (AT4_GRANTS: the
 * hfs_grant_* reader references; 0 in the first at4 commit).
 */
static void (*at4_iput_hook)(void);
/* hfs_d_iput's iput: runs a one-shot hook first, so a lookup can land after
 * the dying dentry's token left the chain and before its inode reference
 * goes (the "lookup inside d_iput" interleaving). */
static void at4_iput(struct inode *inode) {
 if(at4_iput_hook){void (*hook)(void)=at4_iput_hook;at4_iput_hook=NULL;hook();}
 iput(inode);
}
/* hfs_lookup's VFS primitives (at4 round 2). d_splice_alias: a directory
 * inode that already has a dentry (at4_alias, a cwd or the parent of an
 * open file) gets that alias back, and the lookup's own inode reference is
 * put, as fs/dcache.c does for a directory alias (__d_find_any_alias,
 * __d_move, iput); otherwise the new dentry gets the inode. hfs_reissue:
 * no view target moves here (ie4 is not under test), so nothing is issued
 * again. */
#define LOOKUP_RCU 0x0040
#define d_inode(dentry) ((dentry)->d_inode)
#define d_set_d_op(dentry,op) ((dentry)->d_op=(op))
static struct dentry *at4_alias;
static struct dentry *d_splice_alias(struct inode *inode,struct dentry *dentry) {
 if(inode&&at4_alias&&at4_alias->d_inode==inode){iput(inode);return at4_alias;}
 dentry->d_inode=inode;return NULL;
}
static bool hfs_reissue(struct hfs_session *session,int *err,unsigned long deadline,const char *opcode) {
 (void)session;(void)err;(void)deadline;(void)opcode;return false;
}
#define iput(inode) at4_iput(inode)
#include "dentry.inc"
#undef iput

static struct dentry at4_parent;
static unsigned at4_issued; /* PATH tokens issued by successful positive LOOKUPs */

static void at4_dentry(struct dentry *d,const char *name,size_t length) {
 *d=(struct dentry){.d_name={(const unsigned char *)name,(u32)length},.d_parent=&at4_parent};
 spin_lock_init(&d->d_lock);
}
/* The actual hfs_lookup_once; a positive result's grant becomes d_fsdata,
 * as hfs_dentry_attach makes it. */
static int at4_lookup(struct fixture_session *f,struct dentry *d,struct inode **out) {
 struct inode dir={.i_sb=&f->super};struct hfs_cap *cap=NULL;
 *out=NULL;
 int err=hfs_lookup_once(&dir,d,&cap,out);
 if(!err&&*out){d->d_fsdata=cap;d->d_inode=*out;at4_issued++;}
 et4_window_check(f->session);
 return err;
}
/* A case's lookup that must succeed, after retirement caught up: a failure
 * names its line and code, the lane, and the first unretired requests. */
static int at4_ok(struct fixture_session *f,struct dentry *d,struct inode **out,int line) {
 et4_settle(f->session); /* retirement keeps up, as the pressure rounds do */
 int err=at4_lookup(f,d,out);
 if(err){
  struct hfs_session *s=f->session;struct et4_lane lane=et4_lane();
  fprintf(stderr,"at4 cases line %d: LOOKUP %.*s gave %d (requests %u, units %u, lane %u/%u/%llu)\n",line,(int)d->d_name.len,(const char *)d->d_name.name,err,
   s->nr_requests,s->window_units,lane.slots,lane.received,(unsigned long long)lane.bytes);
  struct hfs_request *request;unsigned shown=0;
  mutex_lock(&s->lock);
  list_for_each_entry(request,&s->requests,list){
   if(shown++==4)break;
   fprintf(stderr,"at4 cases: unretired #%llu terminal %d adopted %d users %u held %d %.*s\n",(unsigned long long)request->number,
    request->terminal,request->adopted,request->users,request->held,(int)(request->intent.len<60?request->intent.len:60),request->intent.data?request->intent.data:"");
  }
  mutex_unlock(&s->lock);
 }
 return err;
}
#define AT4_OK(f,d,out) at4_ok(f,d,out,__LINE__)
/* The live PATH tokens (count 1) on an inode's forget chain. */
static unsigned at4_tokens(struct inode *inode) {
 unsigned n=0;spin_lock(&inode->i_lock);
 for(struct hfs_forget *x=HFS_I(inode)->forget;x;x=x->next)n+=!!x->count;
 spin_unlock(&inode->i_lock);return n;
}
static bool at4_holds(struct inode *inode,const u8 *token) {
 bool found=false;spin_lock(&inode->i_lock);
 for(struct hfs_forget *x=HFS_I(inode)->forget;x;x=x->next)found|=x->count&&!memcmp(x->cap->token,token,32);
 spin_unlock(&inode->i_lock);return found;
}
static void at4_token(const struct dentry *d,u8 *token) {
 assert(d->d_fsdata);memcpy(token,((const struct hfs_cap *)d->d_fsdata)->token,32);
}
/* A walk of a directory that already has a dentry (at4_alias): the actual
 * hfs_lookup on the fresh dentry, whose d_splice_alias returns the alias.
 * Its directory-alias branch moves the new grant to the alias and lets the
 * old one go. The fresh dentry is left unused and dies (hfs_d_release).
 * Returns how many FORGETs the lookup queued; they stay queued, so the
 * caller decides when the session's worker runs. */
static unsigned at4_relookup(struct fixture_session *f,const char *name,size_t length) {
 struct hfs_session *s=f->session;struct inode dir={.i_sb=&f->super};struct dentry fresh;
 assert(at4_alias);
 et4_settle(s);
 at4_dentry(&fresh,name,length);
 unsigned queued=s->control->count;
 struct dentry *got=hfs_lookup(&dir,&fresh,0);
 if(got!=at4_alias)fprintf(stderr,"at4 relookup %.*s: hfs_lookup gave %ld, not the alias\n",(int)length,name,IS_ERR(got)?PTR_ERR(got):0L);
 assert(got==at4_alias&&!fresh.d_fsdata&&!fresh.d_inode);
 at4_issued++;
 hfs_d_release(&fresh);
 et4_window_check(s);
 return s->control->count-queued;
}
/* GETATTR of a dentry's grant, built by the actual hfs_dcap_write: the copy
 * a reader takes under d_lock; at4_read_send sends it later. */
static void at4_read_copy(struct hfs_buf *args,struct dentry *d) {
 assert(!hfs_args_init(args));
 hfs_buf_literal(args,"{\"object\":");at4_dcap_write(args,d);hfs_buf_literal(args,"}");
}
static int at4_read_send(struct fixture_session *f,struct hfs_buf *args) {
 struct hfs_json *result=NULL;
 int err=hfs_call(f->session,"GETATTR",args,&f->credential,false,&result);
 if(!err)hfs_result_adopt(f->session,result);
 hfs_json_free(result);
 return err;
}
/* A dentry dies (__dentry_kill). Returns how many FORGETs that queued; they
 * then run, and none may block the session. */
static unsigned at4_kill(struct fixture_session *f,struct dentry *d,struct inode *inode) {
 struct hfs_session *s=f->session;unsigned queued=s->control->count;
#if AT4_D_IPUT
 hfs_d_iput(d,inode);
#else
 iput(inode);
#endif
 if(!inode->refs)et4_inode_final(inode);
 hfs_d_release(d);d->d_fsdata=NULL;d->d_inode=NULL;
 queued=s->control->count-queued;
 while(primitive_step_queue(s->control));
 assert(!s->blocked);et4_window_check(s);
 return queued;
}
/* The view and queue setup of et4_inode_sites: an unbound view kept aside,
 * attached only while a new inode registers and while one is evicted. */
static void at4_setup(struct fixture_session *f) {
 struct hfs_session *s=f->session;
 assert(f->root&&!et4_view);
 if(!s->view)assert(!hfs_view_new_unbound(s));
 et4_view=s->view;s->view=NULL;
 et4_control_queue(s);
 at4_parent=(struct dentry){.cap=f->root};
 hfs_cred_free(slot_issuer(f)); /* the process and its unit are in the baseline */
 /* The cases' MKDIR (a REQUEST, whose result nothing adopts) would stop
  * retirement at it. */
 et4_adopt_strays(s);
 et4_settle(s);
}
static void at4_teardown(struct fixture_session *f) {
 f->session->view=et4_view;et4_view=NULL;
}
static int at4_report(char *out,size_t size,struct hfs_session *s,unsigned stats,int err,unsigned peak,unsigned tokens) {
 struct et4_lane lane=et4_lane();
 /* What refused: the window needs room for the unit and the LOOKUP's own
  * request (hfs_window_room_locked); otherwise it was the lane. */
 const char *limit=!err?"none":(u64)s->nr_requests+s->window_units+2>HFS_CLAIM_WINDOW?"window":"lane";
 return snprintf(out,size,"{\"stats\":%u,\"err\":%d,\"limit\":\"%s\",\"peak_tokens\":%u,\"tokens\":%u,\"issued\":%u,"
  "\"window_units\":%u,\"requests\":%u,\"slots\":%u,\"received\":%u,\"bytes\":%llu}",
  stats,err,limit,peak,tokens,at4_issued,s->window_units,s->nr_requests,lane.slots,lane.received,(unsigned long long)lane.bytes);
}

/* PATH_TOKENS n <name hex>: the name's file is held open (its dentry stays)
 * and stat'ed n times. Each stat is one walk: the previous stat's dentry
 * fails revalidation and dies (d_invalidate, dput), then a fresh LOOKUP
 * (the actual hfs_lookup_once) finds the same inode. Retirement runs after
 * each stat, so only what the tokens hold stays. The reply counts the stats
 * that succeeded, the first refusal and which limit refused it, and the
 * most PATH tokens the inode held at once. Without a refusal the dentries
 * then die and the window and the lane must be back at their exact
 * baseline; after a refusal (the earlier code) the state is left as it is
 * and only the measurement is returned. */
static void at4_path_tokens(struct fixture_session *f,unsigned id,unsigned n,const char *hex) {
 struct hfs_session *s=f->session;char name[64];size_t length=decode_hex(hex,name,sizeof(name)-1);name[length]=0;
 at4_setup(f);
 u32 units=s->window_units;struct et4_lane base=et4_lane();
 struct dentry held,walk;struct inode *inode=NULL,*again=NULL;
 at4_dentry(&held,name,length);
 assert(!AT4_OK(f,&held,&inode)&&inode); /* the open file's dentry */
 et4_settle(s);
 unsigned stats=0,peak=at4_tokens(inode);bool live=false;int err=0;
 for(;stats<n;stats++){
  if(live){at4_kill(f,&walk,inode);live=false;}
  at4_dentry(&walk,name,length);
  err=at4_lookup(f,&walk,&again);
  if(err)break;
  assert(again==inode);live=true;
  unsigned now=at4_tokens(inode);if(now>peak)peak=now;
  et4_settle(s);
 }
 char reply[400];int size=at4_report(reply,sizeof(reply),s,stats,err,peak,at4_tokens(inode));
 if(err){done(id,0,reply,size);return;}
 if(live)at4_kill(f,&walk,inode);
 assert(at4_kill(f,&held,inode)==1); /* the close: the inode's own grant */
 et4_settle(s);
 assert(s->window_units==units&&et4_lane_equal(base,et4_lane()));
 at4_teardown(f);
 done(id,0,reply,size);
}

/* The "lookup inside d_iput" hook's target. */
static struct fixture_session *at4_hook_fixture;static struct dentry *at4_hook_dentry;static struct inode *at4_hook_inode;
static void at4_hook_lookup(void) {
 assert(!at4_lookup(at4_hook_fixture,at4_hook_dentry,&at4_hook_inode)&&at4_hook_inode);
}

/* A host namespace change through the session (UNLINK or RENAME under ROOT),
 * its result adopted for retirement. */
static void at4_namespace(struct fixture_session *f,const char *op,const char *from,const char *to) {
 struct hfs_buf args;struct hfs_json *result=NULL;
 assert(!hfs_args_init(&args));
 if(!strcmp(op,"UNLINK")){
  hfs_buf_literal(&args,"{\"name\":");hfs_buf_hex(&args,from,strlen(from));
  hfs_buf_literal(&args,",\"parent\":");hfs_cap_write(&args,f->root);hfs_buf_literal(&args,"}");
 }else{
  hfs_buf_literal(&args,"{\"destination_name\":");hfs_buf_hex(&args,to,strlen(to));
  hfs_buf_literal(&args,",\"destination_parent\":");hfs_cap_write(&args,f->root);
  hfs_buf_literal(&args,",\"no_replace\":true,\"source_name\":");hfs_buf_hex(&args,from,strlen(from));
  hfs_buf_literal(&args,",\"source_parent\":");hfs_cap_write(&args,f->root);hfs_buf_literal(&args,"}");
 }
 int err=hfs_call(f->session,op,&args,&f->credential,false,&result);
 if(err)fprintf(stderr,"at4 %s %s: %d\n",op,from,err);
 assert(!err);
 hfs_result_adopt(f->session,result);hfs_json_free(result);hfs_buf_free(&args);
 et4_settle(f->session);
}

/* PATH_TOKEN_CASES <held hex> <other hex> <renamed hex>: the negative and
 * interleaving cases. held and other are existing files; renamed is free.
 * Each forgotten token is checked by its token bytes, so a FORGET of the
 * wrong record fails here, and a record queued twice runs (and frees)
 * twice under ASan. The Go side counts the FORGET CALLs against the issued
 * tokens. Ends with held unlinked and every dentry dead: the window and the
 * lane back at their exact baseline. */
static void at4_cases(struct fixture_session *f,unsigned id,const char *tail) {
 struct hfs_session *s=f->session;char held_hex[64],other_hex[64],renamed_hex[64];
 char held[32],other[32],renamed[32];
 assert(sscanf(tail,"%63s %63s %63s",held_hex,other_hex,renamed_hex)==3);
 size_t nh=decode_hex(held_hex,held,sizeof(held)-1),no=decode_hex(other_hex,other,sizeof(other)-1),nr=decode_hex(renamed_hex,renamed,sizeof(renamed)-1);
 held[nh]=other[no]=renamed[nr]=0;
 at4_setup(f);
 u32 units=s->window_units;struct et4_lane base=et4_lane();
 struct dentry h0,a,b,c;struct inode *inode=NULL,*got=NULL,*other_inode=NULL;u8 t1[32],t2[32],object[32];
 at4_dentry(&h0,held,nh);assert(!AT4_OK(f,&h0,&inode)&&inode);at4_token(&h0,object);
 assert(at4_tokens(inode)==1);
 /* 1. A different inode: its dentry's death evicts it (its own FORGET)
  * and leaves the held inode's tokens alone; then the held inode's walk
  * dentry dies and only its own token goes. */
 for(unsigned i=0;i<3;i++){
  at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);at4_token(&a,t1);
  at4_dentry(&b,other,no);assert(!AT4_OK(f,&b,&other_inode)&&other_inode&&other_inode!=inode);
  assert(at4_tokens(inode)==2&&at4_tokens(other_inode)==1);
  assert(at4_kill(f,&b,other_inode)==1);
  assert(at4_tokens(inode)==2&&at4_holds(inode,t1)&&at4_holds(inode,object));
  assert(at4_kill(f,&a,inode)==1);
  assert(at4_tokens(inode)==1&&!at4_holds(inode,t1)&&at4_holds(inode,object));
  et4_settle(s);
 }
 /* 2. Two live dentries of the inode (as hard-link aliases): each death
  * forgets exactly its own token. The older one dies first: its token is
  * not the chain's head, so taking the newest record instead fails. */
 at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);at4_token(&a,t1);
 at4_dentry(&b,held,nh);assert(!AT4_OK(f,&b,&got)&&got==inode);at4_token(&b,t2);
 assert(memcmp(t1,t2,32)&&at4_tokens(inode)==3);
 assert(at4_kill(f,&a,inode)==1&&at4_tokens(inode)==2&&at4_holds(inode,t2)&&!at4_holds(inode,t1));
 assert(at4_kill(f,&b,inode)==1&&at4_tokens(inode)==1&&at4_holds(inode,object));
 /* 3. The dentry carrying the inode's own grant dies first: that grant
  * stays (the inode still uses it) and goes with the eviction, once. */
 at4_dentry(&a,other,no);assert(!AT4_OK(f,&a,&other_inode)&&other_inode);
 at4_dentry(&b,other,no);assert(!AT4_OK(f,&b,&got)&&got==other_inode);at4_token(&b,t2);
 assert(at4_kill(f,&a,other_inode)==0&&at4_tokens(other_inode)==2);
 assert(at4_kill(f,&b,other_inode)==2); /* b's token, then the eviction's */
 et4_settle(s);
 /* 4. hfs_lookup's directory alias (the actual branch): with no reader
  * holding it, the alias's old grant is forgotten at once, and the alias
  * carries the new lookup's token from then on. */
 at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);at4_token(&a,t1);
 at4_alias=&a;
 assert(at4_relookup(f,held,nh)==1);at4_alias=NULL;at4_token(&a,t2);
 while(primitive_step_queue(s->control));assert(!s->blocked);
 assert(memcmp(t1,t2,32)&&at4_tokens(inode)==2&&!at4_holds(inode,t1)&&at4_holds(inode,t2));
 assert(at4_kill(f,&a,inode)==1&&at4_tokens(inode)==1);
 /* 5. A lookup inside d_iput: the dying dentry's token has left the chain
  * and its FORGET is queued before the new lookup links its own; only the
  * dying token goes. */
 at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);at4_token(&a,t1);
 at4_dentry(&b,held,nh);
 at4_hook_fixture=f;at4_hook_dentry=&b;at4_hook_inode=NULL;at4_iput_hook=at4_hook_lookup;
 unsigned queued=at4_kill(f,&a,inode);
 assert(!at4_iput_hook||!AT4_D_IPUT);at4_iput_hook=NULL;
 assert(queued==1&&at4_hook_inode==inode&&at4_tokens(inode)==2&&!at4_holds(inode,t1));
 assert(at4_kill(f,&b,inode)==1&&at4_tokens(inode)==1);
 /* 6. The last reference, then a lookup: the eviction queues the whole
  * chain once and the lookup gets a new inode with one token. */
 at4_dentry(&a,other,no);assert(!AT4_OK(f,&a,&other_inode)&&other_inode);
 {
  struct inode *old=other_inode;
  assert(at4_kill(f,&a,old)==1);
  at4_dentry(&b,other,no);assert(!AT4_OK(f,&b,&other_inode)&&other_inode&&at4_tokens(other_inode)==1);
  assert(at4_kill(f,&b,other_inode)==1);
 }
 et4_settle(s);
 /* 7. A rename between lookups: the old name's walk dentry keeps its
  * token, the new name finds the same inode with a new one, the old name
  * is gone (NotFound puts its unit), and both FORGETs succeed. */
 at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);at4_token(&a,t1);
 at4_namespace(f,"RENAME",held,renamed);
 at4_dentry(&b,renamed,nr);assert(!AT4_OK(f,&b,&got)&&got==inode);at4_token(&b,t2);
 at4_dentry(&c,held,nh);assert(!AT4_OK(f,&c,&got)&&!got);
 assert(at4_tokens(inode)==3);
 assert(at4_kill(f,&a,inode)==1&&!at4_holds(inode,t1)&&at4_holds(inode,t2));
 assert(at4_kill(f,&b,inode)==1&&at4_tokens(inode)==1);
 at4_namespace(f,"RENAME",renamed,held);
 /* 8. An unlink between lookups: the walk dentry dies after the name is
  * gone (d_delete's d_iput), then the open file's close evicts the inode;
  * both FORGETs succeed. */
 at4_dentry(&a,held,nh);assert(!AT4_OK(f,&a,&got)&&got==inode);
 at4_namespace(f,"UNLINK",held,NULL);
 at4_dentry(&b,held,nh);assert(!AT4_OK(f,&b,&got)&&!got);
 assert(at4_kill(f,&a,inode)==1&&at4_tokens(inode)==1);
 assert(at4_kill(f,&h0,inode)==1);
 et4_settle(s);
 assert(s->window_units==units&&et4_lane_equal(base,et4_lane()));
 at4_teardown(f);
 char reply[64];int size=snprintf(reply,sizeof(reply),"{\"issued\":%u}",at4_issued);
 done(id,0,reply,size);
}

/* The race, on the cwd (at4_alias) of inode: two readers copy T_old, a walk
 * replaces it, the worker runs, then the readers send; then a reader that
 * is answered before the next walk holds nothing back. */
static void at4_alias_race(struct fixture_session *f,struct dentry *cwd,struct inode *inode,const char *name,size_t length) {
 struct hfs_session *s=f->session;struct hfs_buf first,second;u8 old[32];
 at4_token(cwd,old);
 at4_read_copy(&first,cwd);at4_read_copy(&second,cwd);
 unsigned queued=at4_relookup(f,name,length);
 while(primitive_step_queue(s->control));assert(!s->blocked);
 int err=at4_read_send(f,&first);
 if(err){fprintf(stderr,"at4 alias race: a reader's copied token was answered %d after the replacement queued %u FORGET(s)\n",err,queued);abort();}
 assert(!queued&&!at4_holds(inode,old)); /* retired: off the chain, its FORGET waiting */
 unsigned count=s->control->count;
 hfs_buf_free(&first); /* the first reader is answered; the second still holds T_old */
 assert(s->control->count==count);
 assert(!at4_read_send(f,&second));
 hfs_buf_free(&second); /* the last reader: T_old's FORGET, once */
 assert(s->control->count==count+1);
 while(primitive_step_queue(s->control));assert(!s->blocked);
 assert(!at4_holds(inode,old)&&at4_tokens(inode)==2);
 at4_token(cwd,old);
 at4_read_copy(&first,cwd);assert(!at4_read_send(f,&first));hfs_buf_free(&first);
 assert(at4_relookup(f,name,length)==1);
 while(primitive_step_queue(s->control));assert(!s->blocked&&!at4_holds(inode,old));
}

/* PATH_TOKEN_ALIAS <dir hex> <rounds>: a directory in use (a cwd: its
 * dentry stays) walked again and again. Each walk is a fresh LOOKUP whose
 * d_splice_alias returns the cwd's dentry, so the actual hfs_lookup alias
 * branch gives the cwd the new token and lets the old one go: the inode
 * holds at most its own grant and the cwd's current token, and every
 * replaced token is FORGOTTEN once.
 *
 * Then the race of at4's round-1 review: readers copy the cwd's token
 * T_old under d_lock (the actual hfs_dcap_write) and send it after a walk
 * replaced it. The session's worker runs whatever that replacement queued
 * before the readers send, which is the interleaving the guest cannot
 * exclude; T_old's FORGET must therefore wait for the last reader: each
 * reader's GETATTR succeeds (no Stale), and T_old's FORGET is queued once,
 * when the last reader's buffer goes (hfs_buf_free), not by the first.
 *
 * Ends with the cwd's dentry dead (its token, then the eviction's own
 * grant): the window and the lane back at their exact baseline. */
static void at4_alias_cases(struct fixture_session *f,unsigned id,const char *tail) {
 struct hfs_session *s=f->session;char hex[64],name[32];unsigned rounds;
 assert(sscanf(tail,"%63s %u",hex,&rounds)==2&&rounds>=2);
 size_t length=decode_hex(hex,name,sizeof(name)-1);name[length]=0;
 at4_setup(f);
 u32 units=s->window_units;struct et4_lane base=et4_lane();
 struct dentry cwd;struct inode *inode=NULL;u8 object[32],before[32],after[32];
 at4_dentry(&cwd,name,length);assert(!AT4_OK(f,&cwd,&inode)&&inode);at4_token(&cwd,object);
 at4_alias=&cwd;
 unsigned peak=at4_tokens(inode);
 for(unsigned round=0;round<rounds;round++){
  at4_token(&cwd,before);
  unsigned queued=at4_relookup(f,name,length);at4_token(&cwd,after);
  unsigned now=at4_tokens(inode);if(now>peak)peak=now;
  /* The first replacement lets the inode's own grant go from the cwd, but
   * the inode keeps it; every later one forgets the replaced token. */
  if(queued!=(round?1u:0u)||now>2||!at4_holds(inode,after)||!at4_holds(inode,object)||(round&&at4_holds(inode,before))){
   fprintf(stderr,"at4 alias round %u: queued %u, tokens %u (peak %u)\n",round,queued,now,peak);abort();
  }
  while(primitive_step_queue(s->control));assert(!s->blocked);
 }
 at4_alias_race(f,&cwd,inode,name,length);
 at4_alias=NULL;
 assert(at4_kill(f,&cwd,inode)==2); /* the cwd's token, then the eviction's own grant */
 et4_settle(s);
 assert(s->window_units==units&&et4_lane_equal(base,et4_lane()));
 at4_teardown(f);
 char reply[96];int size=snprintf(reply,sizeof(reply),"{\"issued\":%u,\"peak_tokens\":%u,\"getattrs\":3}",at4_issued,peak);
 done(id,0,reply,size);
}

static bool at4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 if(!strcmp(operation,"PATH_TOKENS")){
  unsigned n;int used=0;assert(sscanf(tail,"%u %n",&n,&used)==1);
  at4_issued=0;at4_path_tokens(f,id,n,tail+used);return true;
 }
 if(!strcmp(operation,"PATH_TOKEN_CASES")){at4_issued=0;at4_cases(f,id,tail);return true;}
 if(!strcmp(operation,"PATH_TOKEN_ALIAS")){at4_issued=0;at4_alias_cases(f,id,tail);return true;}
 return false;
}
