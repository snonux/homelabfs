/* SPDX-License-Identifier: GPL-2.0-only */
/* bt4: what an unused dentry keeps. Included by consumer.c after
 * at4_test.inc, whose fixtures it reuses (at4_dentry, the actual hfs_lookup
 * on at4's d_splice_alias, at4_read_copy/at4_read_send, at4_namespace, the
 * token checks) together with et4's inode cache and lane readings.
 *
 * hfs_d_revalidate returns 0, so a cached dentry is never used again: the
 * next walk of its name invalidates it and looks the name up afresh. Until
 * then (or until memory pressure) the VFS keeps an unused dentry on its LRU,
 * and with it everything the dentry holds:
 * - a positive one its inode, so the inode's PATH tokens with their prepaid
 *   FORGET units and claim-window slots (et4), and its own capability;
 * - a negative one that was positive when its name was removed (d_delete
 *   after UNLINK or RMDIR) the capability in d_fsdata, which keeps the
 *   completion package of the reply it was parsed from.
 * bt4 adds the d_delete operation (hfs_d_delete, dentry.inc): dput then
 * kills a dentry when its last user leaves. Before bt4 hfs_dops has no
 * d_delete, the model below keeps the dentry as the VFS does, and the same
 * commands are the measurement and the red-first run.
 *
 * The dcache is modelled, not run. The model follows fs/dcache.c of the
 * pinned kernel (v6.1.190) for exactly the decisions bt4 depends on:
 * - dput/retain_dentry: the last user's dput kills an unhashed dentry and
 *   one whose d_op->d_delete returns nonzero, and otherwise keeps it;
 * - __dentry_kill: unhash, dentry_unlink_inode (d_iput, or iput), then
 *   d_release;
 * - d_delete: the only user's dentry becomes negative and stays hashed; a
 *   dentry with other users is only unhashed;
 * - a walk (lookup_dcache/lookup_slow): a hashed dentry of the name is
 *   revalidated, and on 0 invalidated (unhashed; killed once unused), then
 *   the name is looked up on a new dentry (the actual hfs_lookup);
 * - memory pressure (the shrinker): every unused dentry is killed.
 * Between those steps runs the actual code: hfs_lookup, hfs_mkdir,
 * hfs_rmdir, hfs_unlink (namespace.inc), hfs_d_iput, hfs_d_release and the
 * inode lifetime, against the real host.
 */
typedef unsigned short umode_t;
#define d_instantiate(dentry,inode) ((dentry)->d_inode=(inode))
#include "namespace.inc"

/* A dentry with the two VFS fields the model decides on: its user count
 * (d_lockref.count) and whether it is hashed. */
struct bt4_dentry { struct dentry d; char name[40]; unsigned count; bool hashed,live; };
static struct bt4_dentry bt4_table[192];
static unsigned bt4_issued; /* PATH tokens issued: positive LOOKUPs and MKDIRs */

static void bt4_run_queue(struct hfs_session *s) {
 while(primitive_step_queue(s->control));
 assert(!s->blocked);et4_window_check(s);
}
/* dentry_unlink_inode: the dentry loses its inode through d_iput (or plain
 * iput); the last reference evicts the inode inside that iput. */
static void bt4_unlink_inode(struct fixture_session *f,struct bt4_dentry *b) {
 struct inode *inode=b->d.d_inode;
 b->d.d_inode=NULL;
 if(b->d.d_op&&b->d.d_op->d_iput)b->d.d_op->d_iput(&b->d,inode);else iput(inode);
 if(!inode->refs)et4_inode_final(inode);
 bt4_run_queue(f->session);
}
/* __dentry_kill. The FORGETs it queues run at once, as the session's worker
 * would, and none may block the session. */
static void bt4_kill(struct fixture_session *f,struct bt4_dentry *b) {
 assert(b->live&&!b->count);
 b->hashed=false;
 if(b->d.d_inode)bt4_unlink_inode(f,b);
 if(b->d.d_op&&b->d.d_op->d_release)b->d.d_op->d_release(&b->d);
 b->d.d_fsdata=NULL;b->live=false;
 bt4_run_queue(f->session);
}
/* dput: the last user leaves. retain_dentry keeps a hashed dentry unless
 * its d_delete operation says otherwise. Returns whether it was kept. */
static bool bt4_dput(struct fixture_session *f,struct bt4_dentry *b) {
 assert(b->live&&b->count);
 if(--b->count)return true;
 if(b->hashed&&!(b->d.d_op&&b->d.d_op->d_delete&&b->d.d_op->d_delete(&b->d)))return true;
 bt4_kill(f,b);
 return false;
}
/* d_delete, after a successful UNLINK or RMDIR. */
static void bt4_d_delete(struct fixture_session *f,struct bt4_dentry *b) {
 assert(b->live&&b->d.d_inode);
 if(b->count==1)bt4_unlink_inode(f,b);else b->hashed=false;
}
/* The unused dentries the dcache still keeps. */
static unsigned bt4_cached(void) {
 unsigned n=0;
 for(unsigned i=0;i<ARRAY_SIZE(bt4_table);i++)n+=bt4_table[i].live&&!bt4_table[i].count;
 return n;
}
/* Memory pressure: the shrinker kills every unused dentry. */
static void bt4_pressure(struct fixture_session *f) {
 for(unsigned i=0;i<ARRAY_SIZE(bt4_table);i++)if(bt4_table[i].live&&!bt4_table[i].count)bt4_kill(f,&bt4_table[i]);
}
static struct bt4_dentry *bt4_find(const char *name) {
 for(unsigned i=0;i<ARRAY_SIZE(bt4_table);i++)if(bt4_table[i].live&&bt4_table[i].hashed&&!strcmp(bt4_table[i].name,name))return &bt4_table[i];
 return NULL;
}
static struct bt4_dentry *bt4_new(const char *name) {
 unsigned i;
 for(i=0;i<ARRAY_SIZE(bt4_table)&&bt4_table[i].live;i++);
 assert(i<ARRAY_SIZE(bt4_table)&&strlen(name)<sizeof(bt4_table[i].name));
 struct bt4_dentry *b=&bt4_table[i];
 memset(b,0,sizeof(*b));strcpy(b->name,name);
 at4_dentry(&b->d,b->name,strlen(name));
 b->live=true;b->count=1;
 return b;
}
/* A walk's cached dentry of the name: hfs_d_revalidate never keeps it, so
 * it is invalidated, and dies unless someone still uses it. */
static void bt4_invalidate(struct fixture_session *f,const char *name) {
 struct bt4_dentry *old=bt4_find(name);
 if(!old)return;
 assert(old->d.d_op&&old->d.d_op->d_revalidate&&!old->d.d_op->d_revalidate(&old->d,0));
 old->hashed=false;
 if(!old->count)bt4_kill(f,old);
}
/* One walk of a name under ROOT: the caller becomes a user of the dentry it
 * returns (positive or negative). With alias, a directory dentry in use,
 * at4's d_splice_alias hands the actual hfs_lookup that dentry, whose alias
 * branch moves the new grant to it; the walk's own dentry is then dropped
 * unused and the alias is hashed again (__d_move). */
static int bt4_walk(struct fixture_session *f,const char *name,struct bt4_dentry *alias,struct bt4_dentry **out) {
 struct inode dir={.i_sb=&f->super};
 *out=NULL;
 bt4_invalidate(f,name);
 struct bt4_dentry *b=bt4_new(name);
 at4_alias=alias?&alias->d:NULL;
 struct dentry *got=hfs_lookup(&dir,&b->d,0);
 at4_alias=NULL;
 et4_window_check(f->session);
 if(IS_ERR(got)){assert(!b->d.d_fsdata&&!b->d.d_inode);b->live=false;return PTR_ERR(got);}
 if(got){
  assert(alias&&got==&alias->d&&!b->d.d_fsdata&&!b->d.d_inode);
  hfs_d_release(&b->d);b->live=false;
  alias->count++;alias->hashed=true;bt4_issued++;
  bt4_run_queue(f->session);
  *out=alias;return 0;
 }
 b->hashed=true;bt4_issued+=!!b->d.d_inode;
 *out=b;return 0;
}

/* The syscalls. Each walks, runs the actual operation, lets its dentry go
 * and lets retirement catch up, so that only what a dentry keeps stays. */
static int bt4_mkdir(struct fixture_session *f,const char *name) {
 struct inode dir={.i_sb=&f->super};struct bt4_dentry *b;
 int err=bt4_walk(f,name,NULL,&b);
 if(err)return err;
 if(b->d.d_inode)err=-EEXIST;
 else{
  et4_attr_mode=S_IFDIR|0750;
  err=hfs_mkdir(&init_user_ns,&dir,&b->d,0750);
  et4_attr_mode=S_IFREG|0600;
  bt4_issued+=!err;
 }
 bt4_dput(f,b);et4_settle(f->session);
 return err;
}
/* unlink(2) or rmdir(2); alias as for bt4_walk. */
static int bt4_remove(struct fixture_session *f,const char *name,bool directory,struct bt4_dentry *alias) {
 struct inode dir={.i_sb=&f->super};struct bt4_dentry *b;
 int err=bt4_walk(f,name,alias,&b);
 if(err)return err;
 if(!b->d.d_inode)err=-ENOENT;
 else err=directory?hfs_rmdir(&dir,&b->d):hfs_unlink(&dir,&b->d);
 if(!err)bt4_d_delete(f,b);
 bt4_dput(f,b);et4_settle(f->session);
 return err;
}
/* stat(2) of a name: the walk alone (the GETATTR adds nothing a dentry
 * keeps). */
static int bt4_stat(struct fixture_session *f,const char *name) {
 struct bt4_dentry *b;
 int err=bt4_walk(f,name,NULL,&b);
 if(err)return err;
 err=b->d.d_inode?0:-ENOENT;
 bt4_dput(f,b);et4_settle(f->session);
 return err;
}

/* A walk that must find the name; its user keeps the dentry (an open file,
 * a cwd, a request in progress). */
static struct bt4_dentry *bt4_use(struct fixture_session *f,const char *name,int line) {
 struct bt4_dentry *b=NULL;
 et4_settle(f->session);
 int err=bt4_walk(f,name,NULL,&b);
 if(err||!b->d.d_inode){fprintf(stderr,"bt4 line %d: walk of %s gave %d\n",line,name,err);abort();}
 return b;
}
#define BT4_USE(f,name) bt4_use(f,name,__LINE__)
/* GETATTR through the dentry's grant (the actual hfs_dcap_write). */
static int bt4_getattr(struct fixture_session *f,struct bt4_dentry *b) {
 struct hfs_buf args;
 at4_read_copy(&args,&b->d);
 int err=at4_read_send(f,&args);
 hfs_buf_free(&args);
 bt4_run_queue(f->session);et4_settle(f->session);
 return err;
}
/* LINK of the object behind old to a new name under ROOT, as hfs_link
 * sends it. */
static void bt4_link(struct fixture_session *f,struct bt4_dentry *old,const char *name) {
 struct hfs_buf args;struct hfs_json *result=NULL;
 assert(!hfs_args_init(&args));
 hfs_buf_literal(&args,"{\"name\":");hfs_buf_hex(&args,name,strlen(name));
 hfs_buf_literal(&args,",\"object\":");at4_dcap_write(&args,&old->d);
 hfs_buf_literal(&args,",\"parent\":");hfs_cap_write(&args,f->root);hfs_buf_literal(&args,"}");
 int err=hfs_call(f->session,"LINK",&args,&f->credential,false,&result);
 if(err)fprintf(stderr,"bt4 LINK %s: %d\n",name,err);
 assert(!err);
 hfs_result_adopt(f->session,result);hfs_json_free(result);hfs_buf_free(&args);
 bt4_run_queue(f->session);et4_settle(f->session);
}

/* What the lane and the window hold beyond a baseline. */
struct bt4_held { long slots,received,units;long long bytes; };
struct bt4_run { struct fixture_session *f;struct et4_lane base;u32 units;char prefix[24],file[32]; };
static struct bt4_held bt4_held(const struct bt4_run *r) {
 struct et4_lane now=et4_lane();
 return (struct bt4_held){(long)now.slots-(long)r->base.slots,(long)now.received-(long)r->base.received,
  (long)r->f->session->window_units-(long)r->units,(long long)now.bytes-(long long)r->base.bytes};
}
static int bt4_held_json(char *out,size_t size,const char *key,struct bt4_held held) {
 return snprintf(out,size,",\"%s\":{\"slots\":%ld,\"received\":%ld,\"units\":%ld,\"bytes\":%lld}",key,held.slots,held.received,held.units,held.bytes);
}
static void bt4_name(const struct bt4_run *r,const char *kind,unsigned i,char *out,size_t size) {
 assert((size_t)snprintf(out,size,"%s%s%03u",r->prefix,kind,i)<size);
}
/* One name of a DENTRY_NAMES mode. */
static int bt4_names_step(const struct bt4_run *r,const char *mode,unsigned i) {
 char name[40];bt4_name(r,"",i,name,sizeof(name));
 if(!strcmp(mode,"removed")){
  int err=bt4_mkdir(r->f,name);
  return err?err:bt4_remove(r->f,name,true,NULL);
 }
 int err=bt4_stat(r->f,name);
 if(!strcmp(mode,"negative"))return err==-ENOENT?0:err?err:-EEXIST;
 return err;
}
/* The "cached" mode's names: n hard links of the existing file, made before
 * the measured stats and left in place. Links give many names that exist at
 * once for one LINK each and one inode, and nothing else that changes the
 * lane; each name's dentry still carries its own PATH token and unit, as
 * for an ls -l of a big directory. They are not removed again because of
 * a limit of this rig's host (pre-existing, on main too; traced by lv4, see
 * the README): it enrolls 64 KiB of SourceBytes, the host's catalog never
 * shrinks, and after one CREATE, 25 MKDIRs and 25 RMDIRs it is full. The
 * 26th MKDIR is then refused -28, or, when a FORGET is the CALL that no
 * longer fits, that FORGET stays pending and the next cell is never
 * answered (read as EIO). So a test stays well under 50 namespace changes.
 * The dentry the making used is let go and shrunk away, so only the stats
 * are measured. */
static void bt4_names_make(const struct bt4_run *r,unsigned n) {
 struct bt4_dentry *file=BT4_USE(r->f,r->file);
 for(unsigned i=0;i<n;i++){
  char name[40];bt4_name(r,"",i,name,sizeof(name));
  bt4_link(r->f,file,name);
 }
 bt4_dput(r->f,file);
 bt4_pressure(r->f);et4_settle(r->f->session);
}
/* How long the unused dentries keep what the names left: over further
 * unrelated work (four lookups of missing names and retirement), until a
 * removed name is looked up again (which frees that one name's share), and
 * until memory pressure (which frees all). Returns the JSON's length. */
static int bt4_names_duration(const struct bt4_run *r,const char *mode,unsigned names,char *out,size_t size) {
 char name[40];int used=0;
 for(unsigned i=0;i<4;i++){bt4_name(r,"x",i,name,sizeof(name));(void)bt4_stat(r->f,name);}
 used+=bt4_held_json(out+used,size-used,"after_other_work",bt4_held(r));
 if(!strcmp(mode,"removed")&&names){bt4_name(r,"",0,name,sizeof(name));(void)bt4_stat(r->f,name);}
 used+=bt4_held_json(out+used,size-used,"after_relookup",bt4_held(r));
 bt4_pressure(r->f);et4_settle(r->f->session);
 used+=bt4_held_json(out+used,size-used,"after_pressure",bt4_held(r));
 return used;
}

/* DENTRY_NAMES <mode> <n> <prefix hex> <file hex>: n distinct names under
 * ROOT, each used once and never again; file is an existing file.
 * - removed: mkdir then rmdir (the leaves zq3's T1 to T4 removed);
 * - negative: a lookup of a name that does not exist;
 * - cached: a stat of an existing name (an ls -l of a big directory).
 * The reply says how many names succeeded, the first refusal and which
 * limit refused it, how many unused dentries the dcache kept, and what they
 * hold of the lane and the window beyond the baseline: after the first
 * name, after the last, and for how long (bt4_names_duration). When no
 * dentry was kept and nothing was refused, the window and the lane must be
 * at their exact baseline. */
static void bt4_names(struct fixture_session *f,unsigned id,const char *tail) {
 struct hfs_session *s=f->session;char mode[16],hex[48],file[64];unsigned n,names=0;int err=0;
 assert(sscanf(tail,"%15s %u %47s %63s",mode,&n,hex,file)==4);
 struct bt4_run r={.f=f};r.prefix[decode_hex(hex,r.prefix,sizeof(r.prefix)-1)]=0;
 r.file[decode_hex(file,r.file,sizeof(r.file)-1)]=0;
 bool cached=!strcmp(mode,"cached");
 at4_setup(f);
 r.base=et4_lane();r.units=s->window_units;bt4_issued=0;
 if(cached)bt4_names_make(&r,n);
 struct bt4_held first={0},held;
 for(;names<n;names++){
  err=bt4_names_step(&r,mode,names);
  if(err)break;
  if(!names)first=bt4_held(&r);
 }
 unsigned retained=bt4_cached();struct et4_lane lane=et4_lane();held=bt4_held(&r);
 const char *limit=!err?"none":(u64)s->nr_requests+s->window_units+2>HFS_CLAIM_WINDOW?"window":"lane";
 char reply[1200];int used=snprintf(reply,sizeof(reply),"{\"mode\":\"%s\",\"names\":%u,\"err\":%d,\"limit\":\"%s\",\"retained\":%u,"
  "\"lane_slots\":%u,\"lane_received\":%u,\"lane_bytes\":%llu,\"window_units\":%u,\"requests\":%u",
  mode,names,err,limit,retained,lane.slots,lane.received,(unsigned long long)lane.bytes,s->window_units,s->nr_requests);
 used+=bt4_held_json(reply+used,sizeof(reply)-used,"first",first);
 used+=bt4_held_json(reply+used,sizeof(reply)-used,"held",held);
 used+=bt4_names_duration(&r,mode,names,reply+used,sizeof(reply)-used);
 if(!err){et4_settle(s);assert(!bt4_cached()&&s->window_units==r.units&&et4_lane_equal(r.base,et4_lane()));}
 used+=snprintf(reply+used,sizeof(reply)-used,",\"issued\":%u}",bt4_issued);
 assert((size_t)used<sizeof(reply));
 at4_teardown(f);
 done(id,0,reply,used);
}

/* The cases' checks. A case ends with no unused dentry kept and the window
 * and the lane at their exact baseline. */
static void bt4_clean(const struct bt4_run *r,int line) {
 struct hfs_session *s=r->f->session;
 et4_settle(s);
 struct bt4_held held=bt4_held(r);
 if(bt4_cached()||held.slots||held.received||held.units||held.bytes){
  fprintf(stderr,"bt4 cases line %d: %u unused dentries kept; held %ld slots, %ld Received, %ld units, %lld bytes\n",
   line,bt4_cached(),held.slots,held.received,held.units,held.bytes);
  abort();
 }
}
#define BT4_CLEAN(r) bt4_clean(r,__LINE__)
/* An answer the cases do not prescribe (a request through the grant of a
 * name that is gone), logged by the Go test. */
static void bt4_note(const char *what,int err) {
 printf("L bt4 %s: answered %d\n",what,err);fflush(stdout);
}
/* rename(2): both names are walked, RENAME is sent, and both dentries are
 * let go. hfs_rename does not d_move (FS_RENAME_DOES_D_MOVE), so the old
 * name's dentry stays where it was. */
static void bt4_rename(struct fixture_session *f,const char *from,const char *to) {
 struct bt4_dentry *old=BT4_USE(f,from),*new=NULL;
 assert(!bt4_walk(f,to,NULL,&new)&&!new->d.d_inode);
 at4_namespace(f,"RENAME",from,to);
 bt4_dput(f,old);bt4_dput(f,new);et4_settle(f->session);
}

/* 1. A dentry in use keeps its capability: while one user is left it is
 * neither killed nor does it lose its grant, a request through that grant
 * succeeds, and another walk's dentry of the same file dies alone. */
static void bt4_case_in_use(const struct bt4_run *r,const char *held) {
 struct fixture_session *f=r->f;struct hfs_buf args;u8 object[32],token[32];
 struct bt4_dentry *open=BT4_USE(f,held);struct inode *inode=open->d.d_inode;
 at4_token(&open->d,object);
 open->count++; /* a second user of the same dentry */
 at4_read_copy(&args,&open->d);
 assert(bt4_dput(f,open)); /* one user leaves while its request is in flight */
 assert(open->live&&open->d.d_fsdata&&open->d.d_inode==inode&&at4_holds(inode,object));
 assert(!at4_read_send(f,&args));hfs_buf_free(&args);
 struct bt4_dentry *walk=BT4_USE(f,held); /* a stat of the open file */
 assert(walk!=open&&walk->d.d_inode==inode&&at4_tokens(inode)==2);
 at4_token(&walk->d,token);
 assert(!bt4_dput(f,walk)&&!walk->live);
 assert(at4_tokens(inode)==1&&!at4_holds(inode,token)&&at4_holds(inode,object)&&open->live&&open->d.d_fsdata);
 assert(!bt4_getattr(f,open));
 assert(!bt4_dput(f,open)); /* the close */
 BT4_CLEAN(r);
}
/* 2. A lookup while the last user's dput kills the name's dentry (inside
 * d_iput, after its token left the chain): the new dentry gets the same
 * inode and its own token, and only the dying token goes. */
static struct fixture_session *bt4_hook_fixture;static const char *bt4_hook_name;static struct bt4_dentry *bt4_hook_dentry;
static void bt4_hook_walk(void) {
 assert(!bt4_walk(bt4_hook_fixture,bt4_hook_name,NULL,&bt4_hook_dentry)&&bt4_hook_dentry->d.d_inode);
}
static void bt4_case_iput(const struct bt4_run *r,const char *held) {
 struct fixture_session *f=r->f;u8 token[32],racer[32];
 struct bt4_dentry *open=BT4_USE(f,held),*walk=BT4_USE(f,held);struct inode *inode=open->d.d_inode;
 at4_token(&walk->d,token);
 bt4_hook_fixture=f;bt4_hook_name=held;bt4_hook_dentry=NULL;at4_iput_hook=bt4_hook_walk;
 assert(!bt4_dput(f,walk)&&!at4_iput_hook&&bt4_hook_dentry);
 at4_token(&bt4_hook_dentry->d,racer);
 assert(bt4_hook_dentry->d.d_inode==inode&&at4_tokens(inode)==2&&!at4_holds(inode,token)&&at4_holds(inode,racer));
 assert(!bt4_getattr(f,bt4_hook_dentry));
 assert(!bt4_dput(f,bt4_hook_dentry)&&at4_tokens(inode)==1);
 assert(!bt4_dput(f,open));
 BT4_CLEAN(r);
}
/* 3. A hard-linked inode whose other name stays in use. First a second
 * name is made and removed: its dentry dies with its own token, and the
 * open file keeps its grant and still answers. Then the open file's own
 * name is removed while a third name is in use: the open dentry is only
 * invalidated, keeps its grant until its close, and the inode's own grant
 * (the open file's) outlives that dentry for the remaining name. Returns
 * the remaining name's dentry, still in use. */
static struct bt4_dentry *bt4_case_links(const struct bt4_run *r,const char *held,const char *second,const char *third) {
 struct fixture_session *f=r->f;u8 object[32],token[32];
 struct bt4_dentry *open=BT4_USE(f,held);struct inode *inode=open->d.d_inode;
 at4_token(&open->d,object);
 bt4_link(f,open,second);
 assert(!bt4_remove(f,second,false,NULL));
 assert(!bt4_cached()&&at4_tokens(inode)==1&&at4_holds(inode,object)&&open->live&&open->d.d_fsdata);
 assert(!bt4_getattr(f,open));
 bt4_link(f,open,third);
 struct bt4_dentry *other=BT4_USE(f,third);
 at4_token(&other->d,token);
 assert(other->d.d_inode==inode&&at4_tokens(inode)==2);
 assert(!bt4_remove(f,held,false,NULL));
 assert(!bt4_cached()&&open->live&&!open->hashed&&open->d.d_fsdata&&open->d.d_inode==inode&&at4_tokens(inode)==2);
 bt4_note("GETATTR through the open dentry of an unlinked name",bt4_getattr(f,open)); /* nothing blocks */
 assert(!bt4_dput(f,open)); /* the close: the dentry goes, the inode's own grant stays */
 assert(at4_tokens(inode)==2&&at4_holds(inode,object)&&at4_holds(inode,token)&&other->live&&other->d.d_fsdata);
 assert(!bt4_getattr(f,other));
 return other;
}
/* 4. A rename while the old name's dentry is in use: the rename's own
 * dentries die, the one in use keeps its grant (the host's answer to a
 * request through it is logged, and nothing blocks), and each name's later
 * walk leaves nothing. Ends with the file removed. */
static void bt4_case_rename(const struct bt4_run *r,struct bt4_dentry *other,const char *third,const char *renamed) {
 struct fixture_session *f=r->f;struct inode *inode=other->d.d_inode;u8 token[32];
 at4_token(&other->d,token);
 bt4_rename(f,third,renamed);
 assert(!bt4_cached()&&other->live&&other->d.d_fsdata&&at4_tokens(inode)==2&&at4_holds(inode,token));
 bt4_note("GETATTR through the in-use dentry of a renamed name",bt4_getattr(f,other));
 assert(other->live&&other->d.d_fsdata&&at4_holds(inode,token));
 assert(!bt4_stat(f,renamed)&&bt4_stat(f,third)==-ENOENT);
 assert(!bt4_cached()&&at4_tokens(inode)==2&&at4_holds(inode,token));
 assert(!bt4_dput(f,other)); /* its token, then the eviction's own grant */
 assert(!bt4_remove(f,renamed,false,NULL));
 BT4_CLEAN(r);
}
/* 5. A lookup racing a removal. A directory in use (a cwd, a walk through
 * it) has a request in flight that copied its grant. The rmdir's walk is
 * the actual hfs_lookup alias branch: it gets the same dentry and replaces
 * that grant. d_delete finds a second user, so the dentry is only unhashed:
 * it stays positive and keeps its grant after the rmdir's dput, the
 * in-flight request is answered without blocking the session, and the last
 * user's dput ends it. */
static void bt4_case_race(const struct bt4_run *r,const char *name) {
 struct fixture_session *f=r->f;struct hfs_session *s=f->session;struct hfs_buf args;u8 before[32],after[32];
 assert(!bt4_mkdir(f,name));
 struct bt4_dentry *cwd=BT4_USE(f,name);struct inode *inode=cwd->d.d_inode;
 at4_token(&cwd->d,before);
 at4_read_copy(&args,&cwd->d);
 assert(!bt4_remove(f,name,true,cwd));
 assert(cwd->live&&cwd->count==1&&!cwd->hashed&&cwd->d.d_inode==inode&&cwd->d.d_fsdata);
 at4_token(&cwd->d,after);
 assert(memcmp(before,after,32)&&at4_holds(inode,after));
 int err=at4_read_send(f,&args);
 hfs_buf_free(&args);bt4_run_queue(s);
 bt4_note("the in-flight GETATTR of a directory removed meanwhile",err);
 assert(!bt4_dput(f,cwd));
 assert(bt4_stat(f,name)==-ENOENT);
 BT4_CLEAN(r);
}

/* DENTRY_CASES <held hex> <prefix hex>: the negative cases of bt4's rule
 * (in the order above). held is an existing file; the other names are made
 * from the prefix. Ends with held removed. */
static void bt4_cases(struct fixture_session *f,unsigned id,const char *tail) {
 char held_hex[64],prefix_hex[48],held[32],second[40],third[40],renamed[40],directory[40];
 assert(sscanf(tail,"%63s %47s",held_hex,prefix_hex)==2);
 held[decode_hex(held_hex,held,sizeof(held)-1)]=0;
 struct bt4_run r={.f=f};r.prefix[decode_hex(prefix_hex,r.prefix,sizeof(r.prefix)-1)]=0;
 bt4_name(&r,"l",2,second,sizeof(second));bt4_name(&r,"l",3,third,sizeof(third));
 bt4_name(&r,"r",0,renamed,sizeof(renamed));bt4_name(&r,"d",0,directory,sizeof(directory));
 at4_setup(f);
 r.base=et4_lane();r.units=f->session->window_units;bt4_issued=0;
 bt4_case_in_use(&r,held);
 bt4_case_iput(&r,held);
 bt4_case_rename(&r,bt4_case_links(&r,held,second,third),third,renamed);
 bt4_case_race(&r,directory);
 at4_teardown(f);
 char reply[64];int size=snprintf(reply,sizeof(reply),"{\"issued\":%u}",bt4_issued);
 done(id,0,reply,size);
}

static bool bt4_command(struct fixture_session *f,const char *operation,unsigned id,const char *tail) {
 if(!strcmp(operation,"DENTRY_NAMES")){bt4_names(f,id,tail);return true;}
 if(!strcmp(operation,"DENTRY_CASES")){bt4_cases(f,id,tail);return true;}
 return false;
}
