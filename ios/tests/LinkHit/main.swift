// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

var failures = 0
func check(_ ok: Bool, _ name: String) {
    print(ok ? "ok    \(name)" : "FAIL  \(name)")
    if !ok { failures += 1 }
}

let font = LinkFont.systemFont(ofSize: 18)
let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
let styled = try! AttributedString(markdown: "See [docs](https://docs.example.com) and\nthen [plan](https://plan.example.com) today", options: options)
func hit(_ x: CGFloat, _ y: CGFloat, width: CGFloat = 600) -> String? {
    LinkHit.url(in: styled, font: font, width: width, at: CGPoint(x: x, y: y))?.host
}
// "See " is about 36 points wide at 18, and the link follows it on line one.
check(hit(50, 10) == "docs.example.com", "a hold on the first link's words is that link")
check(hit(60, 32) == "plan.example.com", "a hold on the second line's link is that link")
check(hit(4, 10) == nil, "a hold on plain words is no link")
check(hit(400, 10) == nil, "a hold past the end of a line is no link")
check(hit(50, 200) == nil, "a hold below the text is no link")
if failures > 0 { exit(1) }
