// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// What the owner calls people (docs/design/outbound-messages.md, "What the
// owner calls people"): a nickname or a bare first name, and who they mean by
// it. One is entered for them (nickname_set, by an agent on their word), or it
// is learned from a message they approved. It is a fact about the owner, so the service holds it once for every device,
// in the remembered table with the rest of what every device shares, one row
// a name. The names are the owner's own data and are in no source file.
const nicknameSource = "nickname"

const (
	// A learned name with several people means the one messaged most by it
	// only when that is plain: this often, and this many times the next.
	nicknameClearUses  = 3
	nicknameClearTimes = 3
	// The most people kept for one name, and words given to the recogniser.
	nicknamePeople = 8
	nicknameTerms  = 40
)

// nicknamePerson is one person a name has meant.
type nicknamePerson struct {
	// Name is theirs in the owner's Signal contacts, and Account their Signal
	// account id once a message to them by this name was sent.
	Name    string `json:"name"`
	Account string `json:"account,omitempty"`
	// Uses is how many messages the owner approved to them by this name, and
	// Last when the last was sent (ms).
	Uses int   `json:"uses"`
	Last int64 `json:"last,omitempty"`
	// Entered says a program said so outright, for the owner: nothing checks
	// that they did, so they are shown it (nicknameNotice), and it outranks
	// what they approved only in who is proposed, with the prompt saying what
	// it changes (teaches). Picked says the owner approved a message whose
	// prompt said the name now means this person: like Uses, it is what they
	// approved, and nothing a program does takes it away.
	Entered bool `json:"entered,omitempty"`
	Picked  bool `json:"picked,omitempty"`
}

type nickname struct {
	Alias  string           `json:"alias"`
	People []nicknamePerson `json:"people"`
	At     int64            `json:"at"`
	// Removed says the name proposes nobody now. Whom the owner approved by
	// it is kept, since any program can remove a name, and the prompt of the
	// next message that uses it has to say whom it has meant (teaches).
	Removed bool `json:"removed,omitempty"`
	// Before is whom the notice that stands about the name says it meant,
	// earliest first: the next notice says them too (nicknameNotice).
	Before []string `json:"before,omitempty"`
}

// propose has the entry at i, or none (-1), be who a program proposes for the
// name. Anyone else it only proposed goes, and everyone the owner has approved
// a message to by the name stays.
func (n *nickname) propose(i int) {
	for j := range n.People {
		n.People[j].Entered = j == i
	}
	n.People = slices.DeleteFunc(n.People, func(p nicknamePerson) bool { return p.Uses == 0 && !p.Entered })
}

// nicknames is what the owner calls people, over the remembered facts.
type nicknames struct {
	facts *rememberedFacts
	now   func() time.Time
}

// nicknameKey is a name as it is known by: case and spacing aside.
func nicknameKey(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }

// meant is who a name means: the one the owner entered, else the one they
// picked, else the only one, else the one they plainly message most by it.
// A removed name means nobody.
func (n nickname) meant() *nicknamePerson {
	if n.Removed {
		return nil
	}
	for _, is := range []func(nicknamePerson) bool{
		func(p nicknamePerson) bool { return p.Entered },
		func(p nicknamePerson) bool { return p.Picked },
	} {
		if i := slices.IndexFunc(n.People, is); i >= 0 {
			return &n.People[i]
		}
	}
	switch len(n.People) {
	case 0:
		return nil
	case 1:
		return &n.People[0]
	}
	order := slices.Clone(n.People)
	slices.SortStableFunc(order, nicknameOrder)
	if first := order[0]; first.Uses >= nicknameClearUses && first.Uses >= nicknameClearTimes*order[1].Uses {
		return &first
	}
	return nil
}

// entered is the person a program entered for the name, or nil.
func (n nickname) entered() *nicknamePerson {
	if i := slices.IndexFunc(n.People, func(p nicknamePerson) bool { return p.Entered }); i >= 0 {
		return &n.People[i]
	}
	return nil
}

// approved is who the name means by the messages the owner approved alone,
// whatever was entered since. Nil when they approved none by it, or several
// people's with none of them plainly the one.
func (n nickname) approved() *nicknamePerson {
	used := nickname{}
	for _, p := range n.People {
		if p.Uses > 0 {
			p.Entered = false
			used.People = append(used.People, p)
		}
	}
	return used.meant()
}

// has is whom the name has meant, by name: whoever the owner approved it for
// (everyone, when it was several and none plainly the one), and then whoever
// it means now, if a program entered someone else.
func (n nickname) has() []string {
	var names []string
	if p := n.approved(); p != nil {
		names = append(names, p.Name)
	} else {
		used := slices.DeleteFunc(slices.Clone(n.People), func(p nicknamePerson) bool { return p.Uses == 0 })
		slices.SortStableFunc(used, nicknameOrder)
		names = nicknameNames(used)
	}
	if p := n.meant(); p != nil {
		names = append(names, p.Name)
	}
	return nicknameJoin(nil, names)
}

// nicknameJoin adds names to those a notice says already, each once. The
// first is kept whatever is added: it is whom the name meant when the owner
// last had nothing to be told.
func nicknameJoin(before, names []string) []string {
	out := slices.Clone(before)
	for _, name := range names {
		if !slices.ContainsFunc(out, func(o string) bool { return nicknameKey(o) == nicknameKey(name) }) {
			out = append(out, name)
		}
	}
	for len(out) > nicknamePeople {
		out = slices.Delete(out, 1, 2)
	}
	return out
}

// is says the entry is this person: their account, or, for one entered by
// name and not messaged yet, their name.
func (p nicknamePerson) is(name, account string) bool {
	return p.Account == account || p.Account == "" && nicknameKey(p.Name) == nicknameKey(name)
}

// outboundMeaning is what approving a message teaches about a name the owner
// uses: that it means the person the message goes to, and whom it meant until
// now (Was): someone else, the same name on another Signal account, or ""
// for nobody. The prompt says it (outboundWho), and nothing is learned that a
// signed prompt did not say. The sender's request holds it under these keys
// (approved.rs, Called).
type outboundMeaning struct {
	Name string `json:"name"`
	Was  string `json:"was"`
	// Said is a move to another account that the sender's own line says
	// (DIFFERENT ACCOUNT), so this one would only repeat it.
	Said bool `json:"-"`
}

// teaches is what a message to this person, approved, would change about who
// the name means, or nil when it changes nothing. picked says the proposal
// itself told who the owner meant.
//
// It is the one rule for the prompt and for what is learned. A name moves
// from one person to another, or from one account to another, only by a
// message whose prompt said so. A removed name that the owner has approved
// before means whoever they next approve by it, so that is said too.
func (n nickname) teaches(alias, name, account string, picked bool) *outboundMeaning {
	entered := n.entered()
	used := slices.ContainsFunc(n.People, func(p nicknamePerson) bool { return p.Uses > 0 })
	picked = picked || entered != nil && entered.is(name, account) || n.Removed && used
	before := n.approved()
	if (before == nil || before.is(name, account)) && entered != nil && !entered.is(name, account) {
		if !picked {
			return nil
		}
		// Picking this person takes the name from the one entered.
		before = entered
	}
	moved := func(from string) *outboundMeaning {
		if nicknameKey(from) == nicknameKey(name) {
			from = name
		}
		return &outboundMeaning{Name: alias, Was: from}
	}
	// Whether counting this message alone would make the name mean them.
	tips := func() bool {
		after := nickname{People: slices.Clone(n.People)}
		after.count(name, account, 0)
		p := after.approved()
		return p != nil && p.is(name, account)
	}
	switch {
	case before != nil && before.is(name, account):
		return nil
	case before != nil:
		if picked || nicknameKey(before.Name) == nicknameKey(name) || tips() {
			return moved(before.Name)
		}
		return nil
	}
	others := slices.DeleteFunc(slices.Clone(n.People), func(p nicknamePerson) bool { return p.Uses == 0 || p.is(name, account) })
	if len(others) > 0 {
		if slices.SortStableFunc(others, nicknameOrder); picked || tips() {
			return moved(others[0].Name)
		}
		return nil
	}
	// The first message by it. A part of their own name says nothing new,
	// unless it was said to be them out of several.
	if picked || !outboundNames(name, alias) {
		return &outboundMeaning{Name: alias}
	}
	return nil
}

// count adds a message to this person, and says which entry is theirs. An
// entry of their name on another account is somebody else until the owner
// approved that it is not (learn).
func (n *nickname) count(name, account string, now int64) int {
	i := slices.IndexFunc(n.People, func(p nicknamePerson) bool { return p.Account == account })
	if i < 0 {
		i = slices.IndexFunc(n.People, func(p nicknamePerson) bool { return p.is(name, account) })
	}
	if i < 0 {
		n.People, i = append(n.People, nicknamePerson{}), len(n.People)
	}
	p := &n.People[i]
	p.Name, p.Account, p.Uses, p.Last = name, account, p.Uses+1, now
	return i
}

// nicknameOrder is most messaged first, then latest.
func nicknameOrder(x, y nicknamePerson) int {
	return cmp.Or(cmp.Compare(y.Uses, x.Uses), cmp.Compare(y.Last, x.Last), strings.Compare(x.Name, y.Name))
}

// allLocked is every name held, the removed ones too. A row that cannot be
// read is an error, never a name with no history: the next change would
// write over what the owner approved. The caller holds facts.mu.
func (k *nicknames) allLocked() ([]nickname, error) {
	var all []nickname
	for r := range k.facts.db.Rows("SELECT value FROM remembered WHERE device = '' AND source = ? ORDER BY key", nicknameSource) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		var n nickname
		if err := json.Unmarshal([]byte(r.Text(0)), &n); err != nil {
			return nil, err
		}
		if n.Alias != "" {
			all = append(all, n)
		}
	}
	return all, nil
}

func (k *nicknames) all() ([]nickname, error) {
	k.facts.mu.Lock()
	defer k.facts.mu.Unlock()
	return k.allLocked()
}

// change revises one name's row and keeps it.
func (k *nicknames) change(alias string, edit func(*nickname)) error {
	key := nicknameKey(alias)
	err := func() error {
		k.facts.mu.Lock()
		defer k.facts.mu.Unlock()
		all, err := k.allLocked()
		if err != nil {
			return err
		}
		n := nickname{Alias: strings.Join(strings.Fields(alias), " ")}
		if i := slices.IndexFunc(all, func(o nickname) bool { return nicknameKey(o.Alias) == key }); i >= 0 {
			n = all[i]
		}
		edit(&n)
		n.At = k.now().UnixMilli()
		for r := range k.facts.db.Rows("SELECT at FROM remembered WHERE device = '' AND source = ? AND key = ?", nicknameSource, key) {
			if err := r.Err(); err != nil {
				return err
			}
			n.At = max(n.At, r.Int64(0)+1)
		}
		k.facts.version++
		return k.facts.db.Exec(`INSERT INTO remembered (device, source, key, value, at) VALUES ('', ?, ?, ?, ?)
			ON CONFLICT(device, source, key) DO UPDATE SET value = excluded.value, at = excluded.at`, nicknameSource, key, encoded(n), n.At)
	}()
	if err == nil {
		k.facts.refresh()
	}
	return err
}

// who is who a name means, or, when it is not plain which of several, those,
// most messaged first. Neither is a name nothing is known of.
func (k *nicknames) who(alias string) (*nicknamePerson, []nicknamePerson) {
	all, err := k.all()
	if err != nil {
		return nil, nil
	}
	for _, n := range all {
		if nicknameKey(n.Alias) != nicknameKey(alias) {
			continue
		}
		if p := n.meant(); p != nil || n.Removed {
			return p, nil
		}
		slices.SortStableFunc(n.People, nicknameOrder)
		return nil, n.People
	}
	return nil, nil
}

// messaged is everyone the owner has messaged whose name holds these words,
// by any name, most messaged first.
func (k *nicknames) messaged(words string) []string {
	all, err := k.all()
	if err != nil {
		return nil
	}
	sum := map[string]nicknamePerson{}
	for _, n := range all {
		for _, p := range n.People {
			if p.Uses > 0 && outboundNames(p.Name, words) {
				have := sum[p.Name]
				sum[p.Name] = nicknamePerson{Name: p.Name, Uses: have.Uses + p.Uses, Last: max(have.Last, p.Last)}
			}
		}
	}
	var people []nicknamePerson
	for _, p := range sum {
		people = append(people, p)
	}
	slices.SortFunc(people, nicknameOrder)
	return nicknameNames(people)
}

func nicknameNames(people []nicknamePerson) []string {
	var names []string
	for _, p := range people {
		names = append(names, p.Name)
	}
	return names
}

// enter says who a name means. It takes the name from whoever had it, in who
// is proposed: what the owner approved by it stays, and the prompt of the next
// message says what approving that changes (teaches). before is whom the
// notice of it says the name meant.
func (k *nicknames) enter(alias, name string, before []string) error {
	return k.change(alias, func(n *nickname) {
		n.Removed, n.Before = false, before
		// Two accounts can hold one name, and one of them is meant.
		i := slices.IndexFunc(n.People, func(p nicknamePerson) bool { return nicknameKey(p.Name) == nicknameKey(name) })
		if i < 0 {
			i, n.People = len(n.People), append(n.People, nicknamePerson{Name: name})
		}
		n.propose(i)
	})
}

// known is the row of a name, or one with nobody.
func (k *nicknames) known(alias string) (nickname, error) {
	all, err := k.all()
	if i := slices.IndexFunc(all, func(n nickname) bool { return nicknameKey(n.Alias) == nicknameKey(alias) }); i >= 0 {
		return all[i], err
	}
	return nickname{Alias: strings.Join(strings.Fields(alias), " ")}, err
}

// forget has a name mean nobody. Only what was proposed goes: whom the owner
// approved by it stays, or removing a name and entering it for someone else
// would pass that off as its first use.
func (k *nicknames) forget(alias string, before []string) error {
	return k.change(alias, func(n *nickname) {
		n.propose(-1)
		n.Removed, n.Before = true, before
	})
}

// learn counts a message the owner approved, and that was sent, to a person
// by this name. picked says the proposal told who they meant, and signed is
// what the prompt they approved said it teaches, or nil. What the prompt did
// not say (the name moved meanwhile, or the sender says no such lines) is not
// learned.
func (k *nicknames) learn(alias, name, account string, picked bool, signed *outboundMeaning) error {
	n, err := k.known(alias)
	if err != nil {
		return err
	}
	if want := n.teaches(alias, name, account, picked); want != nil && (signed == nil || signed.Was != want.Was) {
		log.Printf("outbound: a name's meaning was not changed: the approved prompt did not say that it would be")
		return nil
	}
	return k.change(alias, func(n *nickname) {
		// Asked again under the lock that writes.
		want := n.teaches(alias, name, account, picked)
		if want != nil && (signed == nil || signed.Was != want.Was) {
			return
		}
		held := slices.ContainsFunc(n.People, func(p nicknamePerson) bool { return p.Account == account })
		if want != nil && !held && nicknameKey(want.Was) == nicknameKey(name) {
			// The same person on another account, as approved: it is theirs now.
			for i := range n.People {
				if p := &n.People[i]; nicknameKey(p.Name) == nicknameKey(name) {
					p.Account = account
					break
				}
			}
		}
		i := n.count(name, account, k.now().UnixMilli())
		// Used again and approved: it means someone again.
		n.Removed = false
		if want != nil || picked {
			for j := range n.People {
				p := &n.People[j]
				p.Picked = j == i
				p.Entered = p.Entered && (j == i || want == nil)
			}
		}
		if len(n.People) > nicknamePeople {
			// The least used goes, and never the one just messaged or entered.
			slices.SortStableFunc(n.People, func(x, y nicknamePerson) int {
				keep := func(p nicknamePerson) int {
					if p.Entered || p.Picked || p.Account == account {
						return 0
					}
					return 1
				}
				return cmp.Or(cmp.Compare(keep(x), keep(y)), nicknameOrder(x, y))
			})
			n.People = n.People[:nicknamePeople]
		}
	})
}

// nicknamePadValue is a name as the pads are given it: who it means, or who
// it may mean, by name. Account ids stay on the Mac, and so does a person
// only ever asked for by their whole name ("" here): that says no more than
// that they were messaged.
func nicknamePadValue(value string) string {
	var n nickname
	if json.Unmarshal([]byte(value), &n) != nil {
		return ""
	}
	if n.Removed {
		// A device's copy goes. Whom it meant stays on the Mac.
		return encoded(record{"removed": true, "at": n.At})
	}
	if len(n.People) == 1 && nicknameKey(n.People[0].Name) == nicknameKey(n.Alias) {
		return ""
	}
	out := record{"alias": n.Alias, "at": n.At, "names": nicknameNames(n.People)}
	if p := n.meant(); p != nil {
		out["name"] = p.Name
		// Whether the owner has approved a message to this very person by the
		// name. One only entered for them is offered, never taken as said
		// (liveloc.luau).
		if a := n.approved(); a != nil && a.Account == p.Account {
			out["approved"] = true
		}
	}
	return encoded(out)
}

// terms is the words of these names for the recogniser, so that a name the
// owner says is heard as one: each a single word that is plain (voice.Boring),
// the entered names first and then the most used.
func (k *nicknames) terms() []string {
	all, err := k.all()
	if err != nil {
		return nil
	}
	return nicknameTermsOf(all)
}

// nicknameTermsFromRows derives recogniser terms directly from subscribed
// remembered rows (source = 'nickname').
func nicknameTermsFromRows(rows []record) []string {
	var all []nickname
	for _, r := range rows {
		var n nickname
		if json.Unmarshal([]byte(rowText(r, "value")), &n) == nil && n.Alias != "" {
			all = append(all, n)
		}
	}
	return nicknameTermsOf(all)
}

func nicknameTermsOf(all []nickname) []string {
	weight := func(n nickname) int {
		uses := 0
		for _, p := range n.People {
			uses += p.Uses
			if p.Entered {
				uses += 1 << 20
			}
		}
		return uses
	}
	slices.SortStableFunc(all, func(x, y nickname) int { return cmp.Compare(weight(y), weight(x)) })
	var terms []string
	seen := map[string]bool{}
	for _, n := range all {
		if n.Removed {
			continue
		}
		said := n.Alias
		if p := n.meant(); p != nil {
			said += " " + p.Name
		}
		for _, word := range strings.Fields(said) {
			if key := strings.ToLower(word); len(terms) < nicknameTerms && len(word) > 1 && !seen[key] && voice.Boring(word) {
				terms, seen[key] = append(terms, word), true
			}
		}
	}
	return terms
}
