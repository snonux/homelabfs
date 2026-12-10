/* Actual inode attach/eviction and forget worker; inode/workqueue primitives.
 */
#include "forget.inc"
struct inode {
   int i_lock, i_data;
   struct hfs_forget *forget;
};
#define HFS_I(inode) (inode)
static void hfs_view_unregister_inode(struct inode *inode) { (void)inode; }
static void truncate_inode_pages_final(int *mapping) { (void)mapping; }
static void clear_inode(struct inode *inode) { (void)inode; }
static void hfs_cred_free(struct hfs_cred *cred) { free(cred); }
/* hfs_session_block substitute (g64): only its blocked flag; the real one
 * also logs once per session, which this fixture's session cannot name.
 */
static void hfs_session_block(struct hfs_session *session, const char *reason,
                              const char *operation, int err) {
   (void)reason; (void)operation; (void)err;
   session->blocked = true;
}
/* et4 (kt4): hfs_forget_work sends FORGET through hfs_call_cleanup with
 * the record's prepaid unit and puts whatever unit is left afterwards.
 * These counted stand-ins replace the unit charge/put (hfs_session.c):
 * hfs_call_cleanup is hfs_call with control set, so it forwards to the
 * fixture hfs_call above. A successful call models numbering: the request
 * takes the unit and clears the slot. So does one that comes back with a
 * result (sv4: a TERMINAL refusal was numbered too). A failed one without a
 * result models a refusal before numbering: the unit stays on the record.
 * test_units counts live units, so a leaked or doubly put unit fails the
 * test.
 */
struct hfs_cleanup_unit {
   unsigned serial;
};
static unsigned test_units;
static struct hfs_cleanup_unit **expected_slot;
static void hfs_cleanup_reserve_put(struct hfs_cleanup_unit *unit) {
   if (!unit)
      return;
   CHECK(test_units > 0);
   test_units--;
   free(unit);
}
static int hfs_call_cleanup(struct hfs_session *session, const char *opcode,
                            const struct hfs_buf *args,
                            const struct hfs_cred *issuer,
                            struct hfs_cleanup_unit **slot,
                            struct hfs_json **reply) {
   int err;
   CHECK(slot && slot == expected_slot && *slot);
   err = hfs_call(session, opcode, args, issuer, true, reply);
   if (!err || *reply) {
      hfs_cleanup_reserve_put(*slot);
      *slot = NULL;
   }
   return err;
}
static struct work_struct *queued[4];
static unsigned nr_queued;
static void queue_work(int control, struct work_struct *work) {
   (void)control;
   CHECK(nr_queued < 4);
   queued[nr_queued++] = work;
}
#include "inode.inc"
/* A count-1 forget record with a PATH token and a prepaid unit, unlinked. */
static struct hfs_forget *test_record_new(struct hfs_session *session,
                                          struct hfs_cred *cred) {
   struct hfs_forget *record = calloc(1, sizeof(*record));
   struct hfs_json *page = NULL;
   int entries;
   CHECK(record);
   CHECK(!hfs_json_parse(fixture_result, strlen(fixture_result), &page));
   entries = hfs_json_field(page, 0, "entries");
   CHECK(!hfs_cap_parse(session, page,
                        hfs_json_field(page, entries + 1, "capability"),
                        "PATH", &record->cap));
   hfs_json_free(page);
   record->issuer = malloc(sizeof(*cred));
   CHECK(record->issuer);
   *record->issuer = *cred;
   record->count = 1;
   record->unit = calloc(1, sizeof(*record->unit));
   CHECK(record->unit);
   test_units++;
   INIT_LIST_HEAD(&record->list);
   return record;
}
/* The fixture's hfs_session_free for one record that stayed listed. */
static void test_record_free(struct hfs_forget *record) {
   list_del(&record->list);
   hfs_cap_free(record->cap);
   hfs_cred_free(record->issuer);
   hfs_cleanup_reserve_put(record->unit);
   free(record);
}
/* One queued FORGET of test_forget_refusals: the reply or error it meets. */
static void test_forget_run(struct hfs_session *session, unsigned index,
                            struct hfs_forget *record, const char *reply,
                            int error) {
   session->blocked = false;
   terminal_reply = reply;
   transport_error = error;
   expected_issuer = record->issuer;
   expected_slot = &record->unit;
   queued[index]->run(queued[index]);
   terminal_reply = NULL;
   transport_error = 0;
   CHECK(calls == index + 1);
}
/* sv4: a FORGET that the host answers with a TERMINAL NoSpace (its pin
 * release no longer fits SourceBytes) does not block the session. The
 * record stays on session->forgets, as the guest's account of a token the
 * host still holds, without its unit (the numbered request took it), and
 * one line is logged. Every other failure still blocks: a TERMINAL result
 * with another code, and an -ENOSPC that is the guest's own (a full claim
 * window: no result, the unit still on the record). After a refusal the
 * session goes on forgetting: the last record's FORGET succeeds.
 */
static void test_forget_refusals(struct hfs_session *session,
                                 struct hfs_cred *cred) {
   struct inode inode = {0};
   struct hfs_forget *records[4];
   unsigned i;
   INIT_LIST_HEAD(&session->forgets);
   for (i = 0; i < 4; i++) {
      records[i] = test_record_new(session, cred);
      hfs_inode_link_forget(&inode, records[i], session);
      expected_caps[3 - i] = records[i]->cap;
   }
   inode_mode = true;
   calls = nr_queued = warnings = 0;
   hfs_evict_inode(&inode);
   CHECK(nr_queued == 4 && test_units == 4);
   // The host's refusal: no block, the record listed, its unit used.
   test_forget_run(session, 0, records[3], "{\"code\":\"NoSpace\"}", 0);
   CHECK(!session->blocked && warnings == 1);
   CHECK(session->forgets.prev == &records[3]->list && !records[3]->unit);
   CHECK(records[3]->cap == expected_caps[0] && test_units == 3);
   // Another TERMINAL error is not the refusal this handling is for.
   test_forget_run(session, 1, records[2], "{\"code\":\"Stale\"}", 0);
   CHECK(session->blocked && warnings == 1 && !records[2]->unit);
   // Nor is the guest's own -ENOSPC, which never reached the host.
   test_forget_run(session, 2, records[1], NULL, -ENOSPC);
   CHECK(session->blocked && warnings == 1 && records[1]->unit);
   // The session still forgets after a refusal.
   test_forget_run(session, 3, records[0], "{\"code\":\"OK\"}", 0);
   CHECK(!session->blocked && session->forgets.next == &records[1]->list);
   CHECK(test_units == 1);
   for (i = 1; i < 4; i++)
      test_record_free(records[i]);
   CHECK(!test_units && session->forgets.next == &session->forgets);
   inode_mode = false;
}
static void test_inode_tokens(struct hfs_session *session,
                              struct hfs_cred *cred) {
   struct inode inode = {0};
   const char *literals[2] = {fixture_result, fixture_second_result};
   struct hfs_forget *records[2];
   unsigned i;
   INIT_LIST_HEAD(&session->forgets);
   for (i = 0; i < 2; i++) {
      struct hfs_json *page = NULL;
      int entries;
      records[i] = calloc(1, sizeof(*records[i]));
      CHECK(records[i]);
      CHECK(!hfs_json_parse(literals[i], strlen(literals[i]), &page));
      entries = hfs_json_field(page, 0, "entries");
      CHECK(!hfs_cap_parse(session, page,
                           hfs_json_field(page, entries + 1, "capability"),
                           "PATH", &records[i]->cap));
      hfs_json_free(page);
      records[i]->issuer = malloc(sizeof(*cred));
      CHECK(records[i]->issuer);
      *records[i]->issuer = *cred;
      records[i]->count = 1;
      records[i]->unit = calloc(1, sizeof(*records[i]->unit));
      CHECK(records[i]->unit);
      records[i]->unit->serial = i;
      test_units++;
      INIT_LIST_HEAD(&records[i]->list);
      hfs_inode_link_forget(&inode, records[i], session);
   }
   CHECK(inode.forget == records[1] && records[1]->next == records[0]);
   CHECK(memcmp(records[0]->cap->token, records[1]->cap->token, 32));
   expected_caps[0] = records[1]->cap;
   expected_caps[1] = records[0]->cap;
   inode_mode = true;
   calls = 0;
   hfs_evict_inode(&inode);
   // Queued records carry their units to the work (et4): none is put yet.
   CHECK(!inode.forget && nr_queued == 2 && !calls && test_units == 2);
   // First exact token closes independently of its same-object sibling;
   // the numbered FORGET used its unit (the work's put sees NULL).
   transport_error = 0;
   expected_issuer = records[1]->issuer;
   expected_slot = &records[1]->unit;
   queued[0]->run(queued[0]);
   CHECK(calls == 1 && session->forgets.next == &records[0]->list);
   CHECK(test_units == 1);
   // Failed flush/transport keeps the exact second token/issuer inventoried,
   // and, refused before numbering, its unit stays on the record
   // (production puts it at hfs_session_free).
   transport_error = -EIO;
   expected_issuer = records[0]->issuer;
   expected_slot = &records[0]->unit;
   queued[1]->run(queued[1]);
   CHECK(session->blocked && calls == 2);
   CHECK(session->forgets.next == &records[0]->list &&
         records[0]->cap == expected_caps[1]);
   CHECK(records[0]->unit && records[0]->unit->serial == 0 && test_units == 1);
   // Fixture teardown only: production requires protected original-request or
   // whole-session recovery, never an invented successful retry/new claim.
   list_del(&records[0]->list);
   hfs_cap_free(records[0]->cap);
   hfs_cred_free(records[0]->issuer);
   hfs_cleanup_reserve_put(records[0]->unit);
   CHECK(!test_units);
   free(records[0]);
   inode_mode = false;
}
