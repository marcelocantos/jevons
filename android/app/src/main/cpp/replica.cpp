// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
// JNI bridge to the sqlpipe C API. SqlReplica decodes the binary batches.
#include <jni.h>

#include <cmath>
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

#include "../../../../../ios/Jevons/Pad/PadSchema.h"
#include "sqlpipe_capi.h"

extern "C" int sqldeep_register_sqlite(sqlite3* db);

namespace {
struct Handle {
  sqlite3* db = nullptr;
  sqlpipe_replica* replica = nullptr;
  sqlpipe_master* master = nullptr;
  // The module's subscriptions on this database (host.device_watch), made at the first one.
  sqlpipe_query_watch* watch = nullptr;
  std::string scope;
  pad_access access{};
};

Handle* handle(jlong h) { return reinterpret_cast<Handle*>(h); }

jstring jstr(JNIEnv* e, const unsigned char* text, int len);

// The message crosses as UTF-8 bytes, not through ThrowNew: SQLite's text can hold what JNI's
// modified UTF-8 cannot (a NUL, a character outside the Basic Multilingual Plane, a character
// cut short), and CheckJNI aborts a debuggable app on it.
void throwIO(JNIEnv* e, const std::string& message) {
  jclass cls = e->FindClass("java/io/IOException");
  jmethodID ctor = e->GetMethodID(cls, "<init>", "(Ljava/lang/String;)V");
  jstring text = jstr(e, reinterpret_cast<const unsigned char*>(message.data()), static_cast<int>(message.size()));
  if (text) {
    auto error = static_cast<jthrowable>(e->NewObject(cls, ctor, text));
    if (error) e->Throw(error);
    e->DeleteLocalRef(error);
    e->DeleteLocalRef(text);
  }
  e->DeleteLocalRef(cls);
}

// Throws for a failed sqlpipe call; true when it failed.
bool failed(JNIEnv* e, sqlpipe_error err) {
  if (err.code == 0) return false;
  std::string msg = err.msg ? err.msg : "sqlpipe error " + std::to_string(err.code);
  sqlpipe_free_error(err);
  throwIO(e, msg);
  return true;
}

// A Java string as UTF-8. GetStringUTFChars gives modified UTF-8 instead, which writes a
// character outside the Basic Multilingual Plane as two surrogate halves and NUL as two bytes:
// SQLite would store and match those bytes, not the text.
std::string utf8(JNIEnv* e, jstring s) {
  if (!s) return {};
  jclass cls = e->GetObjectClass(s);
  jmethodID getBytes = e->GetMethodID(cls, "getBytes", "(Ljava/lang/String;)[B");
  jstring charset = e->NewStringUTF("UTF-8");
  auto bytes = static_cast<jbyteArray>(e->CallObjectMethod(s, getBytes, charset));
  std::string out;
  if (bytes && !e->ExceptionCheck()) {
    out.resize(e->GetArrayLength(bytes));
    e->GetByteArrayRegion(bytes, 0, static_cast<jsize>(out.size()), reinterpret_cast<jbyte*>(out.data()));
  }
  e->DeleteLocalRef(bytes);
  e->DeleteLocalRef(charset);
  e->DeleteLocalRef(cls);
  return out;
}

// Java strings from SQLite's UTF-8, which may hold what modified UTF-8
// (NewStringUTF) cannot: decode through String(byte[], "UTF-8").
jstring jstr(JNIEnv* e, const unsigned char* text, int len) {
  jbyteArray bytes = e->NewByteArray(len);
  e->SetByteArrayRegion(bytes, 0, len, reinterpret_cast<const jbyte*>(text));
  jclass cls = e->FindClass("java/lang/String");
  jmethodID ctor = e->GetMethodID(cls, "<init>", "([BLjava/lang/String;)V");
  jstring charset = e->NewStringUTF("UTF-8");
  auto out = static_cast<jstring>(e->NewObject(cls, ctor, bytes, charset));
  e->DeleteLocalRef(bytes);
  e->DeleteLocalRef(charset);
  e->DeleteLocalRef(cls);
  return out;
}

jbyteArray bytesOf(JNIEnv* e, const uint8_t* data, size_t len) {
  jbyteArray out = e->NewByteArray(static_cast<jsize>(len));
  if (len) e->SetByteArrayRegion(out, 0, static_cast<jsize>(len), reinterpret_cast<const jbyte*>(data));
  return out;
}

// Takes a sqlpipe buffer as a Java byte array and frees it.
jbyteArray takeBuf(JNIEnv* e, sqlpipe_buf buf) {
  jbyteArray out = bytesOf(e, buf.data, buf.data ? buf.len : 0);
  sqlpipe_free_buf(buf);
  return out;
}

bool bind(JNIEnv* e, sqlite3_stmt* stmt, jobjectArray args) {
  if (!args) return true;
  jsize n = e->GetArrayLength(args);
  jclass cNumber = e->FindClass("java/lang/Number");
  jclass cDouble = e->FindClass("java/lang/Double");
  jclass cFloat = e->FindClass("java/lang/Float");
  jclass cBool = e->FindClass("java/lang/Boolean");
  jclass cString = e->FindClass("java/lang/String");
  jclass cBytes = e->FindClass("[B");
  jmethodID doubleValue = e->GetMethodID(cNumber, "doubleValue", "()D");
  jmethodID longValue = e->GetMethodID(cNumber, "longValue", "()J");
  jmethodID boolValue = e->GetMethodID(cBool, "booleanValue", "()Z");
  for (jsize i = 0; i < n; i++) {
    jobject a = e->GetObjectArrayElement(args, i);
    int at = i + 1;
    if (!a) {
      sqlite3_bind_null(stmt, at);
    } else if (e->IsInstanceOf(a, cBool)) {
      sqlite3_bind_int64(stmt, at, e->CallBooleanMethod(a, boolValue) ? 1 : 0);
    } else if (e->IsInstanceOf(a, cDouble) || e->IsInstanceOf(a, cFloat)) {
      // Luau numbers are doubles: a whole one binds as an integer, as on iOS.
      double v = e->CallDoubleMethod(a, doubleValue);
      if (std::isfinite(v) && std::floor(v) == v && std::fabs(v) < 9.2e18)
        sqlite3_bind_int64(stmt, at, static_cast<sqlite3_int64>(v));
      else
        sqlite3_bind_double(stmt, at, v);
    } else if (e->IsInstanceOf(a, cNumber)) {
      sqlite3_bind_int64(stmt, at, e->CallLongMethod(a, longValue));
    } else if (e->IsInstanceOf(a, cString)) {
      std::string s = utf8(e, static_cast<jstring>(a));
      sqlite3_bind_text(stmt, at, s.data(), static_cast<int>(s.size()), SQLITE_TRANSIENT);
    } else if (e->IsInstanceOf(a, cBytes)) {
      auto arr = static_cast<jbyteArray>(a);
      jsize len = e->GetArrayLength(arr);
      std::vector<jbyte> buf(len);
      if (len) e->GetByteArrayRegion(arr, 0, len, buf.data());
      sqlite3_bind_blob(stmt, at, buf.data(), len, SQLITE_TRANSIENT);
    } else {
      sqlite3_bind_null(stmt, at);
    }
    e->DeleteLocalRef(a);
  }
  return true;
}

sqlite3_stmt* prepare(JNIEnv* e, Handle* h, jstring sql, jobjectArray args) {
  if (!h || !h->db) {
    throwIO(e, "replica closed");
    return nullptr;
  }
  std::string text = utf8(e, sql);
  sqlite3_stmt* stmt = nullptr;
  int rc = pad_prepare(h->db, &h->access, text.c_str(), &stmt, nullptr);
  if (rc != SQLITE_OK) {
    throwIO(e, std::string("replica prepare: ") + sqlite3_errmsg(h->db) + pad_why(&h->access, rc));
    return nullptr;
  }
  // A handle with a replica and no master is a copy; the pad's own database has both.
  if (!stmt || (h->replica && !h->master && !sqlite3_stmt_readonly(stmt))) {
    sqlite3_finalize(stmt);
    throwIO(e, "expected a read-only replica query");
    return nullptr;
  }
  bind(e, stmt, args);
  return stmt;
}

jobject column(JNIEnv* e, sqlite3_stmt* stmt, int i) {
  switch (sqlite3_column_type(stmt, i)) {
    case SQLITE_INTEGER: {
      jclass cls = e->FindClass("java/lang/Long");
      jmethodID of = e->GetStaticMethodID(cls, "valueOf", "(J)Ljava/lang/Long;");
      return e->CallStaticObjectMethod(cls, of, static_cast<jlong>(sqlite3_column_int64(stmt, i)));
    }
    case SQLITE_FLOAT: {
      jclass cls = e->FindClass("java/lang/Double");
      jmethodID of = e->GetStaticMethodID(cls, "valueOf", "(D)Ljava/lang/Double;");
      return e->CallStaticObjectMethod(cls, of, sqlite3_column_double(stmt, i));
    }
    case SQLITE_TEXT:
      return jstr(e, sqlite3_column_text(stmt, i), sqlite3_column_bytes(stmt, i));
    case SQLITE_BLOB:
      return bytesOf(e, static_cast<const uint8_t*>(sqlite3_column_blob(stmt, i)),
                     static_cast<size_t>(sqlite3_column_bytes(stmt, i)));
    default:
      return nullptr;
  }
}
}  // namespace

extern "C" {

JNIEXPORT jlong JNICALL Java_com_canticode_jevons_SqlReplica_open(
    JNIEnv* e, jclass, jstring path, jobjectArray tables) {
  std::string p = utf8(e, path);
  sqlite3* db = nullptr;
  if (sqlite3_open_v2(p.c_str(), &db, SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_NOMUTEX,
                      nullptr) != SQLITE_OK) {
    std::string msg = db ? sqlite3_errmsg(db) : "cannot open";
    sqlite3_close(db);
    throwIO(e, "replica " + p + ": " + msg);
    return 0;
  }
  if (!pad_configure(db)) {
    sqlite3_close(db);
    throwIO(e, "cannot configure replica");
    return 0;
  }
  if (p != ":memory:") sqlite3_exec(db, "PRAGMA journal_mode=WAL", nullptr, nullptr, nullptr);
  // A replica is a copy the daemon can always rebuild (a converge diffs it
  // back), so a commit need not wait for the disk: WAL with NORMAL survives
  // the app being killed, and at worst a power cut costs the last commits,
  // which the next converge restores. Full sync made a model's hundred
  // changesets a hundred flushes on a slow phone.
  if (sqlite3_exec(db, "PRAGMA synchronous=NORMAL; PRAGMA secure_delete=ON", nullptr, nullptr, nullptr) != SQLITE_OK) {
    std::string msg = sqlite3_errmsg(db);
    sqlite3_close(db);
    throwIO(e, "cannot configure replica writes: " + msg);
    return 0;
  }
  sqldeep_register_sqlite(db);
  std::vector<std::string> names;
  jsize n = tables ? e->GetArrayLength(tables) : 0;
  for (jsize i = 0; i < n; i++) {
    auto s = static_cast<jstring>(e->GetObjectArrayElement(tables, i));
    names.push_back(utf8(e, s));
    e->DeleteLocalRef(s);
  }
  std::vector<const char*> filter;
  for (auto& s : names) filter.push_back(s.c_str());
  sqlpipe_replica_config cfg{};
  // Adopt the daemon's schema: a daemon schema change needs no app release.
  cfg.schema_policy = 1;
  cfg.table_filter = filter.data();
  cfg.table_filter_count = filter.size();
  sqlpipe_replica* rep = nullptr;
  if (failed(e, sqlpipe_replica_new(db, cfg, &rep))) {
    sqlite3_close(db);
    return 0;
  }
  auto* h = new Handle{db, rep};
  return reinterpret_cast<jlong>(h);
}

JNIEXPORT void JNICALL Java_com_canticode_jevons_SqlReplica_close(JNIEnv*, jclass, jlong hp) {
  Handle* h = handle(hp);
  if (!h) return;
  if (h->watch) sqlpipe_query_watch_free(h->watch);
  if (h->replica) sqlpipe_replica_free(h->replica);
  if (h->master) sqlpipe_master_free(h->master);
  if (h->db) sqlite3_close(h->db);
  delete h;
}

JNIEXPORT jbyteArray JNICALL Java_com_canticode_jevons_SqlReplica_converge(JNIEnv* e, jclass, jlong hp) {
  sqlpipe_buf buf{};
  if (failed(e, sqlpipe_replica_converge(handle(hp)->replica, &buf))) return nullptr;
  return takeBuf(e, buf);
}

JNIEXPORT jbyteArray JNICALL Java_com_canticode_jevons_SqlReplica_handle(
    JNIEnv* e, jclass, jlong hp, jbyteArray batch) {
  jsize len = e->GetArrayLength(batch);
  std::vector<uint8_t> in(len);
  if (len) e->GetByteArrayRegion(batch, 0, len, reinterpret_cast<jbyte*>(in.data()));
  sqlpipe_buf out{};
  if (failed(e, sqlpipe_replica_handle_messages(handle(hp)->replica, in.data(), in.size(), &out))) return nullptr;
  return takeBuf(e, out);
}

JNIEXPORT void JNICALL Java_com_canticode_jevons_SqlReplica_reset(JNIEnv* e, jclass, jlong hp) {
  failed(e, sqlpipe_replica_reset(handle(hp)->replica));
}

JNIEXPORT jint JNICALL Java_com_canticode_jevons_SqlReplica_state(JNIEnv*, jclass, jlong hp) {
  return sqlpipe_replica_state(handle(hp)->replica);
}

JNIEXPORT jlong JNICALL Java_com_canticode_jevons_SqlReplica_seq(JNIEnv*, jclass, jlong hp) {
  return sqlpipe_replica_current_seq(handle(hp)->replica);
}

JNIEXPORT void JNICALL Java_com_canticode_jevons_SqlReplica_scope(
    JNIEnv* e, jclass, jlong hp, jstring scope) {
  Handle* h = handle(hp);
  h->scope = utf8(e, scope);
  h->access = {h->scope.c_str(), 0};
  if (pad_scope(h->db, scope ? &h->access : nullptr) != SQLITE_OK)
    throwIO(e, "cannot set SQL scope");
}

// Rows into out (a java.util.List): first the String[] of column names,
// then each row's values in order, so no JNI reference outlives its cell.
JNIEXPORT void JNICALL Java_com_canticode_jevons_SqlReplica_query(
    JNIEnv* e, jclass, jlong hp, jstring sql, jobjectArray args, jobject out) {
  Handle* h = handle(hp);
  sqlite3_stmt* stmt = prepare(e, h, sql, args);
  if (!stmt) return;
  jclass cList = e->FindClass("java/util/List");
  jmethodID add = e->GetMethodID(cList, "add", "(Ljava/lang/Object;)Z");
  int n = sqlite3_column_count(stmt);
  jclass cString = e->FindClass("java/lang/String");
  jobjectArray names = e->NewObjectArray(n, cString, nullptr);
  for (int i = 0; i < n; i++) {
    const char* column = sqlite3_column_name(stmt, i);
    if (!column) column = "";
    jstring name = jstr(e, reinterpret_cast<const unsigned char*>(column), static_cast<int>(strlen(column)));
    e->SetObjectArrayElement(names, i, name);
    e->DeleteLocalRef(name);
  }
  e->CallBooleanMethod(out, add, names);
  e->DeleteLocalRef(names);
  int rc;
  while ((rc = sqlite3_step(stmt)) == SQLITE_ROW) {
    for (int i = 0; i < n; i++) {
      jobject v = column(e, stmt, i);
      e->CallBooleanMethod(out, add, v);
      if (v) e->DeleteLocalRef(v);
    }
  }
  std::string err = rc == SQLITE_DONE ? "" : sqlite3_errmsg(h->db);
  sqlite3_finalize(stmt);
  if (!err.empty()) throwIO(e, "replica query: " + err);
}

JNIEXPORT jint JNICALL Java_com_canticode_jevons_SqlReplica_exec(
    JNIEnv* e, jclass, jlong hp, jstring sql, jobjectArray args) {
  Handle* h = handle(hp);
  sqlite3_stmt* stmt = prepare(e, h, sql, args);
  if (!stmt) return 0;
  int rc = sqlite3_step(stmt);
  std::string err = (rc == SQLITE_DONE || rc == SQLITE_ROW) ? "" : sqlite3_errmsg(h->db);
  sqlite3_finalize(stmt);
  if (!err.empty()) {
    throwIO(e, "replica exec: " + err);
    return 0;
  }
  return sqlite3_changes(h->db);
}

// The pad-owned database uses the same bind and message codecs as chat.
JNIEXPORT jlong JNICALL Java_com_canticode_jevons_DeviceSync_open(
    JNIEnv* e, jclass, jstring path, jstring ddl) {
  sqlite3* db = nullptr;
  // As the replicas' databases: a write-ahead log that a commit does not flush to the disk. It
  // survives the app being killed; a power cut can take the last moments, never part of a commit.
  // Two flushes for every keystroke and every log line held the main thread past a handler's
  // whole time limit on a busy device, and readers stood behind them.
  if (sqlite3_open(utf8(e, path).c_str(), &db) != SQLITE_OK ||
      !pad_configure(db) ||
      sqlite3_exec(db, "PRAGMA journal_mode=WAL", nullptr, nullptr, nullptr) != SQLITE_OK ||
      sqlite3_exec(db, "PRAGMA synchronous=NORMAL; PRAGMA secure_delete=ON", nullptr, nullptr, nullptr) != SQLITE_OK ||
      sqlite3_exec(db, utf8(e, ddl).c_str(), nullptr, nullptr, nullptr) != SQLITE_OK) {
    throwIO(e, sqlite3_errmsg(db));
    sqlite3_close(db);
    return 0;
  }
  sqldeep_register_sqlite(db);
  char why[512] = "";
  sqlpipe_master* master = nullptr;
  if (!pad_channels_ready(db, {why, sizeof why}) || !pad_open_master(db, &master, {why, sizeof why})) {
    sqlite3_close(db);
    throwIO(e, std::string("device database: ") + why);
    return 0;
  }
  return reinterpret_cast<jlong>(new Handle{db, nullptr, master});
}

// The Master again, over the pad's tables as they are now (PadChannels.h).
JNIEXPORT void JNICALL Java_com_canticode_jevons_DeviceSync_remaster(JNIEnv* e, jclass, jlong hp) {
  Handle* h = handle(hp);
  char why[512] = "";
  if (!pad_open_master(h->db, &h->master, {why, sizeof why})) throwIO(e, std::string("device database: ") + why);
}

// The service's tables in the same database (PadChannels.h): the Replica's own calls are
// SqlReplica's, on the same handle, once prepare says there is one.
JNIEXPORT jboolean JNICALL Java_com_canticode_jevons_ServiceTables_prepare(JNIEnv* e, jclass, jlong hp) {
  Handle* h = handle(hp);
  char why[512] = "";
  if (!pad_open_replica(h->db, &h->replica, {why, sizeof why})) {
    throwIO(e, std::string("the service's tables: ") + why);
    return JNI_FALSE;
  }
  return h->replica ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jboolean JNICALL Java_com_canticode_jevons_ServiceTables_follow(JNIEnv* e, jclass, jlong hp, jstring names) {
  Handle* h = handle(hp);
  char why[512] = "";
  int changed = pad_follow(h->db, &h->replica, utf8(e, names).c_str(), why, sizeof why);
  if (changed < 0) throwIO(e, why);
  return changed > 0 ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL Java_com_canticode_jevons_ServiceTables_forget(JNIEnv* e, jclass, jlong hp) {
  Handle* h = handle(hp);
  char why[512] = "";
  if (!pad_forget_incoming(h->db, &h->replica, why, sizeof why)) throwIO(e, why);
}

JNIEXPORT jboolean JNICALL Java_com_canticode_jevons_ServiceTables_importOld(JNIEnv* e, jclass, jlong hp, jstring path) {
  char why[512] = "";
  int more = pad_import(handle(hp)->db, utf8(e, path).c_str(), why, sizeof why);
  if (more < 0) throwIO(e, why);
  return more > 0 ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jstring JNICALL Java_com_canticode_jevons_ServiceTables_scope(JNIEnv* e, jclass, jlong hp) {
  char* scope = pad_service_scope(handle(hp)->db);
  jstring out = scope ? jstr(e, reinterpret_cast<const unsigned char*>(scope), static_cast<int>(strlen(scope))) : nullptr;
  sqlite3_free(scope);
  return out;
}

// host.device_schema (PadSchema.h): tables[i] is what statements[i] declares.
JNIEXPORT jboolean JNICALL Java_com_canticode_jevons_DeviceSync_declare(
    JNIEnv* e, jclass, jlong hp, jobjectArray tables, jobjectArray statements) {
  Handle* h = handle(hp);
  jsize n = e->GetArrayLength(statements);
  std::vector<std::string> names, sql;
  for (jsize i = 0; i < n; i++) {
    auto name = static_cast<jstring>(e->GetObjectArrayElement(tables, i));
    auto statement = static_cast<jstring>(e->GetObjectArrayElement(statements, i));
    names.push_back(utf8(e, name));
    sql.push_back(utf8(e, statement));
    e->DeleteLocalRef(name);
    e->DeleteLocalRef(statement);
  }
  std::vector<const char*> name_ptrs, sql_ptrs;
  for (jsize i = 0; i < n; i++) {
    name_ptrs.push_back(names[i].c_str());
    sql_ptrs.push_back(sql[i].c_str());
  }
  char why[512];
  int changed = pad_declare(h->db, n, name_ptrs.data(), sql_ptrs.data(), why, sizeof why);
  if (changed < 0) {
    throwIO(e, std::string("device_schema: ") + why);
    return JNI_FALSE;
  }
  return changed ? JNI_TRUE : JNI_FALSE;
}

// A second connection to the same database, for reading only: it sees every commit made before
// the read, and never waits for the one being made.
JNIEXPORT jlong JNICALL Java_com_canticode_jevons_DeviceSync_openReader(JNIEnv* e, jclass, jstring path) {
  sqlite3* db = nullptr;
  if (sqlite3_open_v2(utf8(e, path).c_str(), &db, SQLITE_OPEN_READONLY, nullptr) != SQLITE_OK || !pad_configure(db)) {
    throwIO(e, sqlite3_errmsg(db));
    sqlite3_close(db);
    return 0;
  }
  sqldeep_register_sqlite(db);
  return reinterpret_cast<jlong>(new Handle{db});
}

JNIEXPORT jbyteArray JNICALL Java_com_canticode_jevons_DeviceSync_messages(
    JNIEnv* e, jclass, jlong hp, jbyteArray message) {
  sqlpipe_buf out{};
  // sqlpipe builds insert patchsets in its own attached :memory: database.
  // No Luau runs in this synchronous call on the single writer.
  if (!handle(hp)->master) {  // the last remaster could not
    Java_com_canticode_jevons_DeviceSync_remaster(e, nullptr, hp);
    if (e->ExceptionCheck()) return nullptr;
  }
  auto* master = handle(hp)->master;
  auto* db = handle(hp)->db;
  struct Restore {
    sqlite3* db;
    ~Restore() { sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 0); }
  } restore{db};
  sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 1);
  if (message) {
    std::vector<uint8_t> wire(e->GetArrayLength(message));
    e->GetByteArrayRegion(message, 0, wire.size(), reinterpret_cast<jbyte*>(wire.data()));
    if (failed(e, sqlpipe_master_handle_message(master, wire.data(), wire.size(), &out))) return nullptr;
  } else if (failed(e, sqlpipe_master_flush(master, &out))) return nullptr;
  return takeBuf(e, out);
}

// host.device_watch: a subscription to a query over the device database, kept by sqlpipe's query
// watch (its own session on the writer's connection, so every write through it is seen, whoever
// made it). The statement is first prepared as any module read is, under the module's read scope:
// one the policy refuses is never subscribed. Returns the encoded QueryResult: the subscription's
// id and its rows now.
JNIEXPORT jbyteArray JNICALL Java_com_canticode_jevons_DeviceSync_watchSubscribe(
    JNIEnv* e, jclass, jlong hp, jstring sql, jstring scope) {
  Handle* h = handle(hp);
  char why[512];
  if (!pad_watch_check(h->db, utf8(e, scope).c_str(), utf8(e, sql).c_str(), why, sizeof why)) {
    throwIO(e, std::string("device_watch: ") + why);
    return nullptr;
  }
  if (!h->watch && failed(e, sqlpipe_query_watch_new(h->db, &h->watch))) return nullptr;
  sqlpipe_buf out{};
  if (failed(e, sqlpipe_query_watch_subscribe(h->watch, utf8(e, sql).c_str(), &out))) return nullptr;
  return takeBuf(e, out);
}

JNIEXPORT void JNICALL Java_com_canticode_jevons_DeviceSync_watchUnsubscribe(
    JNIEnv* e, jclass, jlong hp, jlong id) {
  Handle* h = handle(hp);
  if (h->watch) failed(e, sqlpipe_query_watch_unsubscribe(h->watch, static_cast<uint64_t>(id)));
}

// The subscriptions whose rows changed since the last call, encoded [u32 count][QueryResult]...
// and then the queries that failed; null when nothing is watched or nothing changed.
JNIEXPORT jbyteArray JNICALL Java_com_canticode_jevons_DeviceSync_watchNotify(JNIEnv* e, jclass, jlong hp) {
  Handle* h = handle(hp);
  if (!h->watch) return nullptr;
  sqlpipe_buf out{};
  if (failed(e, sqlpipe_query_watch_notify(h->watch, &out))) return nullptr;
  if (!out.data) return nullptr;
  return takeBuf(e, out);
}

}  // extern "C"
