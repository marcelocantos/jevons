# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The credential check fails on each way a credential has crossed into Luau, a row or a log, and passes what stays native."""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402

# What the pad did until 2026-12-25, and its nearest variations.
CROSSINGS = {
    "the pad token handed to a host function": ("a.luau", "host.set_pad_token(res.token, cb)"),
    "a request of the module's own making": ("a.luau", 'host.request("POST", "/v1/pad/pair", body, cb)'),
    "a keystore read": ("a.luau", 'host.keychain_get("cars", cb)'),
    "a token read from an answer": ("a.luau", "local t = res.token"),
    "a token read by its name": ("a.luau", 'local t = res["pad_token"]'),
    "a passphrase given to the host": ("a.luau", 'host.wifi_join({ prefix = P, passphrase = AP }, cb)'),
    "an API key in the bundle": ("a.luau", 'local api_key = "x"'),
    "a credential typed where Luau reads it": ("a.luau", '{ type = "text_field", id = "p", secure = true }'),
    "a pairing code typed where Luau reads it": ("a.luau", '{\n type = "text_field",\n id = "pairing.code",\n value = p.code }'),
    "a pairing link read by the module": ("a.luau", 'local prefix = "jevons://pair?"'),
    "a token logged by the module": ("a.luau", "host.log(device_token)"),
    "a host function that takes the token": ("A.java", 'String[] HOSTS = {"refresh", "set_pad_token"};'),
    "a host function that reads the keystore": ("A.swift", 'static let hostFunctions = [\n        "after", "keychain_get",\n    ]'),
    "a request function": ("A.java", 'private static final String[] HOSTS = {"request"};'),
    "a token in Android's answer": ("A.java", 'answer.send(map("status", "paired", "token", token));'),
    "a token in iOS's answer": ("A.swift", 'return ["status": "paired", "token": token]'),
    "a token put in an iOS answer": ("A.swift", 'told["pad_token"] = token'),
    "a key in a device row": ("A.java", 'device.state("voice", map("api_key", key));'),
    "a logged Android token": ("A.java", 'HostLog.i("pair", "got " + padToken);'),
    "a logged iOS token": ("A.swift", 'HostLog.i("pair", "got \\(outcome.token ?? "")")'),
    "a logged service key": ("internal/service/a.go", 'log.Printf("key %s", speechKey)'),
    "the host by another name": ("a.luau", 'local h: any = host\nh.request("POST", "/v1/pad/pair", body, cb)'),
    "a keystore read by another name": ("a.luau", 'local h: any = host\nh.keychain_get("cars", cb)'),
    "the token set by another name": ("a.luau", 'local h: any = host\nh.set_pad_token(t, cb)'),
    "a renamed host's request kept for later": ("a.luau", "local h = host\nlocal ask = h.request"),
    "the host cast": ("a.luau", '(host :: any).request("GET", "/v1/x", nil, cb)'),
    "the host in a table": ("a.luau", 'deps.host.keychain_get("x", cb)'),
    "the host as an argument": ("a.luau", 'local function ask(h: any) h.request("GET", "/v1/x", nil, cb) end'),
    "the host by index": ("a.luau", 'host["request"]("GET", "/v1/x", nil, cb)'),
    "a keystore read by index": ("a.luau", "local h = host\nh['keychain_get']('x', cb)"),
    "a host function named at run time": ("a.luau", 'host["key" .. "chain_get"]("x", cb)'),
    "a host function named by a variable": ("a.luau", "local h: any = host\nh[name](cb)"),
    "a text field with its id first": ("a.luau", '{ id = "pairing.code", type = "text_field", value = p.code }'),
    "a text field with a table between": ("a.luau", '{ id = "wifi.password", style = { pad = 4 }, type = "text_field" }'),
    "a text field whose id is a constant": ("a.luau", 'local FIELD = "pairing.code"\nreturn { type = "text_field", id = FIELD }'),
    "a pairing code logged on Android": ("A.java", 'HostLog.i("pair", "pairing with " + code);'),
    "a pairing code logged on iOS": ("A.swift", 'HostLog.i("pair", "pairing with \\(code)")'),
    "a link logged on Android": ("A.java", 'HostLog.w("pair", "opened " + link);'),
    "a held code logged": ("A.java", 'HostLog.log("info", "pair", "held " + delivered, null);'),
    "a code read from a link and logged": ("A.swift", 'HostLog.i("pair", "got \\(Pairing.linkCode(url))")'),
    "a keystore value logged": ("A.java", 'HostLog.i("x", secrets.get("pad-token"));'),
    "a secret after a bracket in quotes": ("A.java", 'HostLog.i("pair", "got (1) :)" + code);'),
    "a secret after a quoted quote": ("A.java", "HostLog.i(\"pair\", '\"' + code);"),
    "a service key by a plain name": ("internal/service/a.go", 'log.Printf("key %s", key)'),
    "the configured Soniox key logged": ("internal/service/a.go", 'log.Printf("using %s", s.config.Soniox)'),
    "the configured Google key logged": ("internal/service/a.go", 'log.Println("using", s.config.Speech)'),
    "a grant logged": ("internal/service/a.go", 'log.Printf("made %+v", grant)'),
    "a held grant logged": ("internal/service/a.go", 'log.Printf("made %+v", made.grant)'),
    "a key given to a logger": ("internal/cmd/jevons/a.go", 'logger.Printf("key %s", key)'),
    "a key given to a log function": ("internal/review/a.go", 'c.logf("token %s", token)'),
    "a code logged by a renamed host": ("a.luau", 'local h: any = host\nh.log("code " .. code)'),
    "a code in what a Luau event carries": ("a.luau", 'host.event("x", "y", { was = code })'),
    "a credential column added later": ("a.sql", "ALTER TABLE voice ADD COLUMN api_key TEXT NOT NULL DEFAULT '';"),
    "one added in Go": ("internal/service/a.go", '`alter table "voice" add pad_token TEXT`'),
    "a column given a credential's name": ("a.luau", 'exec("ALTER TABLE share RENAME COLUMN w TO write_token")'),
    "a temporary table's credential": ("a.sql", "create temp table t (password TEXT);"),
    "a credential column": ("a.sql", "CREATE TABLE voice (\n  pk INTEGER PRIMARY KEY,\n  api_key TEXT NOT NULL\n);"),
    "a credential column of the pad's": ("a.luau", 'local DDL = "CREATE TABLE IF NOT EXISTS share (id TEXT PRIMARY KEY, write_token TEXT)"'),
    "Google's key outside its file": ("internal/service/a.go", 'h["X-Goog-Api-Key"] = k'),
    "a grant of Google's key": (check.GOOGLE, "func (Google) Grant(key string) Grant {"),
    "the host read by rawget": ("a.luau", 'local get = rawget(host, "keychain_get")'),
    "the host handed to a function": ("a.luau", "steal(host)"),
    "the host walked": ("a.luau", "for _, f in host do f() end"),
    "the host handed on to a parameter": ("a.luau", "local function f(h: any) local r = h.request end\nf(host)"),
    "the host handed on by another name": ("a.luau", "local h: any = host\nsteal(h)"),
    "the host handed on cast": ("a.luau", "steal((host :: any))"),
    "the host put in a table": ("a.luau", "local deps = { net = host }"),
    "the host renamed twice": ("a.luau", "local h = host\nlocal k = h"),
    "the host returned": ("a.luau", "local function f()\n\treturn host\nend"),
}
NATIVE = {
    "what Luau hears of a pairing": ("a.luau", 'if res.status == "paired" then name = res.device.name end'),
    "whether it is paired": ("a.luau", "return host.connection().has_pad_token == true"),
    "a comment": ("a.luau", "-- the host keeps the token (res.token)"),
    "the reply's token, read natively": ("A.java", 'String token = s(got, "token");'),
    "the reply's token, read natively on iOS": ("A.swift", 'let token = got["token"] as? String ?? ""'),
    "a request's own header": ("A.java", 'request.header("Authorization", "Bearer " + token);'),
    "a log line that only says the word": ("A.java", 'HostLog.w("pair", "the token was refused");'),
    "a log line with a bracket and an apostrophe": ("A.java", 'HostLog.w("pair", "the code (it\'s spent)"); pair(code);'),
    "a part of a grant": ("internal/service/a.go", 'log.Printf("ready (%d s)", made.grant.MaxSeconds)'),
    "an HTTP status": ("A.java", 'HostLog.w("x", "HTTP " + response.code());'),
    "a digest of a key": ("internal/service/a.go", 'log.Printf("%s landed", digest(b.Key))'),
    "a table's key in a log line": ("a.luau", 'host.event("x", "not sent", { key = id })'),
    "a field called request": ("a.luau", 'if type(r.request) == "string" then answers[r.request] = r end'),
    "the bundle's own request": ("a.luau", 'local exchange = require("exchange")\nexchange.request("GET", "/v1/x", nil, cb)'),
    "the host called and renamed": ("a.luau", 'local function f()\n\tlocal h: any = host\n\tif h.x then h.x("host") end\n\t(host :: any).y()\nend'),
    "the name of a renamed host used again elsewhere": ("a.luau", "local function f()\n\tlocal h: any = host\n\th.x()\nend\nlocal function g(h: number)\n\treturn h + 1\nend"),
    "an index of a table like the host": ("a.luau", "local h: any = host\nlocal x = rows[name]"),
    "a message field beside a secret one": ("a.luau", '{ { type = "text_field", id = "chat.draft" }, { type = "secret_field", id = "pairing.code" } }'),
    "a plain column added later": ("a.sql", "ALTER TABLE voice ADD COLUMN tokens INTEGER;"),
    "counts": ("a.sql", "CREATE TABLE usage (day TEXT PRIMARY KEY, tokens INTEGER NOT NULL);"),
    "Google's key where it is used": (check.GOOGLE, 'req.Header.Set("X-Goog-Api-Key", key)'),
}


class Credentials(unittest.TestCase):
    def test_each_crossing_is_caught(self):
        for what, given in CROSSINGS.items():
            with self.subTest(what=what):
                self.assertTrue(check.credential_faults([given])[0], what)

    def test_what_stays_native_passes(self):
        for what, given in NATIVE.items():
            with self.subTest(what=what):
                self.assertEqual(check.credential_faults([given])[0], [], what)

    def test_an_allowance_is_for_its_own_place(self):
        (rel, name) = ("ios/Jevons/SceneModel.swift", "token")
        push = 'var row: [String: Any] = ["platform": "ios", "token": token]'
        self.assertEqual(check.credential_faults([(rel, push)]), ([], {(rel, name)}))
        self.assertTrue(check.credential_faults([("ios/Jevons/Other.swift", push)])[0])
        self.assertTrue(check.credential_faults([(rel, 'answer(["pad_token": token])')])[0])

    def test_a_logged_name_is_allowed_in_its_own_file(self):
        (rel, name), line = ("internal/service/server.go", "key"), 'log.Print(bundleLine(id, key[0], a))'
        self.assertEqual(check.credential_faults([(rel, line)]), ([], {(rel, name)}))
        self.assertTrue(check.credential_faults([("internal/service/other.go", line)])[0])

    def test_everything_that_holds_a_credential_is_read(self):
        read = {path for path, _ in check.credential_files()}
        for path in ("internal/cmd/jevons/main.go", "internal/conversation/pair.go", "internal/voice/google.go", "internal/service/credential.go",
                     "internal/padmod/bundle/pairing.luau", "ios/JevonsNotify/NotificationService.swift"):
            self.assertIn(path, read)
        for folder in ("internal/spyderauth/", "internal/liveloc/", "ios/Jevons/Pad/", "android/app/src/main/java/"):
            self.assertTrue(any(path.startswith(folder) for path in read), folder)

    def test_the_checkout_passes(self):
        check.credentials()


if __name__ == "__main__":
    unittest.main()
