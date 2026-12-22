// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// SecretAnswer on iOS (docs/design/secret-cards.md): the body holds the values only for the
// fields the ask names, a blank or missing field sends nothing, a decline reads no field, and
// what Luau is told of the reply never repeats a value.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }
func object(_ data: Data?) -> [String: Any] {
    data.flatMap { try? JSONSerialization.jsonObject(with: $0) } as? [String: Any] ?? [:]
}

let marker = "SYNTHETIC-pass-7f3a9c21"
let ask = SecretAnswer.Ask([
    "thread_id": "t1", "item_id": "i1",
    "fields": [["name": "password", "field": "secrets.field.k.1"],
               ["name": "other", "field": "chat.draft"]],
])
check("only secrets.field ids are read", ask.fields.count == 1 && ask.fields[0].field == "secrets.field.k.1")
check("a whole ask has no problem", ask.problem == nil)

var read: [String] = []
let body = object(SecretAnswer.body(ask) { id in read.append(id); return id == "secrets.field.k.1" ? marker : "draft text" })
check("the body names the card", body["thread_id"] as? String == "t1" && body["item_id"] as? String == "i1")
check("the body holds the value under the field's name", (body["values"] as? [String: String]) == ["password": marker])
check("no other field is read", read == ["secrets.field.k.1"])

check("a blank field sends nothing", SecretAnswer.body(ask) { _ in "  " } == nil)
check("a field not on screen sends nothing", SecretAnswer.body(ask) { _ in nil } == nil)

let decline = SecretAnswer.Ask(["thread_id": "t1", "item_id": "i1", "decline": true,
                                "fields": [["name": "password", "field": "secrets.field.k.1"]]])
var declineRead = false
let declined = object(SecretAnswer.body(decline) { _ in declineRead = true; return marker })
check("a decline says so", declined["decline"] as? Bool == true && declined["values"] == nil)
check("a decline reads no field", !declineRead)

check("an ask without a card is refused", SecretAnswer.Ask(["fields": []]).problem != nil)
check("a save without fields is refused", SecretAnswer.Ask(["thread_id": "t", "item_id": "i"]).problem != nil)

func reply(_ o: [String: Any]) -> Data { try! JSONSerialization.data(withJSONObject: o) }
check("a saved reply is a status", SecretAnswer.outcome(status: 200, reply: reply(["status": "saved"]), sent: [marker]) as NSDictionary == ["status": "saved"])
let echoed = SecretAnswer.outcome(status: 502, reply: reply(["problem": "bad value \(marker)"]), sent: [marker])
check("a reply that repeats a value is not passed on", !"\(echoed)".contains(marker) && echoed["problem"] != nil)
let plain = SecretAnswer.outcome(status: 400, reply: reply(["problem": "Fill in every field."]), sent: [marker])
check("the service's own words are passed on", plain["problem"] as? String == "Fill in every field.")
check("an odd 200 is a problem, not a status", SecretAnswer.outcome(status: 200, reply: reply(["status": marker]), sent: [marker])["status"] == nil)
check("a gone card says so", SecretAnswer.outcome(status: 410, reply: Data(), sent: [])["problem"] as? String == "This request is no longer waiting.")

for ok in ["https://example.com", "https://example.com:8443/a_b?q={x}#f", "https://example.com/u@v"] {
    check("opens \(ok)", SecretAnswer.safeLink(ok))
}
for no in ["http://example.com", "https://", "https:///path", "https://:443/", "https://bank.example@evil.example/",
           "https://bank.example\\@evil.example", "https://exa mple.com", "file:///x", "HTTPS:example"] {
    check("does not open \(no)", !SecretAnswer.safeLink(no))
}

var ids = Set<String>()
SecretAnswer.fieldIDs(in: ["type": "column", "children": [
    ["type": "secret_field", "id": "secrets.field.k.1"],
    ["type": "text_field", "id": "chat.draft"],
    ["type": "column", "children": [["type": "secret_field", "id": "secrets.field.k.2"]]],
]], into: &ids)
check("every secret field in the tree is found, and only those", ids == ["secrets.field.k.1", "secrets.field.k.2"])

if failures.isEmpty {
    print("SecretAnswer: ok")
} else {
    for f in failures { print("FAIL: \(f)") }
    exit(1)
}
