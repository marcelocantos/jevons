// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Ownership is a source path or a declaration within that path. Routes and
// native/Luau sites without a declaration can use their exact census detail.
type site struct{ file, kind, symbol, detail string }

func classify(raw inventory, exempt map[site]exception) (inventory, error) {
	found := inventory{}
	matched := map[site]int{}
	var problems []string
	for key, lines := range raw {
		fields := strings.Split(key, "\t")
		s := site{fields[2], fields[1], fields[3], fields[4]}
		if rule, ok := exempt[s]; ok {
			matched[s] = len(lines)
			if len(lines) > rule.count {
				positions := slices.Clone(lines)
				slices.Sort(positions)
				problems = append(problems, fmt.Sprintf("%s: over-used sqlpipe exception for %s (%s): expected %d, found %d at lines %v",
					s.file, s.detail, s.symbol, rule.count, len(lines), positions))
			}
			continue
		}
		// Timer exceptions name a particular call. Migration ownership
		// continues to count uses of the operation as a whole.
		if s.kind == "effect" && s.symbol != "-" {
			for _, op := range []string{"host . after", "host . cancel"} {
				if strings.HasPrefix(s.detail, op+" ") {
					s.symbol, s.detail = "-", op
					break
				}
			}
		}
		id := migrationOwner(s)
		for _, line := range lines {
			if id == "" {
				problems = append(problems, fmt.Sprintf("%s:%d: %s %s (%s): add this site to the sqlpipe ownership table in scripts/sqlpipecheck/ownership.go",
					s.file, line, s.kind, s.detail, s.symbol))
				continue
			}
			found.add(id, s.kind, s.file, s.symbol, s.detail, line)
		}
	}
	for s, rule := range exempt {
		if matched[s] < rule.count {
			problems = append(problems, fmt.Sprintf("%s: under-used sqlpipe exception for %s (%s): expected %d, found %d; update scripts/sqlpipecheck/exceptions.go",
				s.file, s.detail, s.symbol, rule.count, matched[s]))
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return nil, fmt.Errorf("sqlpipe ownership and exceptions:\n%s", strings.Join(problems, "\n"))
	}
	return found, nil
}

func migrationOwner(s site) string {
	for _, candidate := range []site{
		s,
		{file: s.file, kind: s.kind, detail: s.detail},
		{file: s.file, kind: s.kind, symbol: s.symbol},
		{file: s.file, kind: s.kind},
		{file: s.file, symbol: s.symbol},
	} {
		if id := siteOwners[candidate]; id != "" {
			return id
		}
	}
	if id := fileOwners[s.file]; id != "" {
		return id
	}
	return packageOwners[path.Dir(s.file)]
}

var packageOwners = map[string]string{
	"internal/chargeplan": "T1595",
	"internal/liveloc":    "T1593",
	"internal/trend":      "T1600",
	"internal/voice":      "T1592",
}

type ownershipGroup struct {
	target, directory, files string
}

func filesByOwner(groups []ownershipGroup) map[string]string {
	owners := map[string]string{}
	for _, group := range groups {
		for _, file := range strings.Fields(group.files) {
			file = path.Join(group.directory, file)
			if owners[file] != "" {
				panic("duplicate sqlpipe owner for " + file)
			}
			owners[file] = group.target
		}
	}
	return owners
}

const (
	android = "android/app/src/main/java/com/canticode/jevons"
	bundle  = "internal/padmod/bundle"
	cli     = "internal/cmd/jevons"
	device  = "ios/Jevons/Device"
	pad     = "ios/Jevons/Pad"
	service = "internal/service"
)

// File-wide ownership is for a cohesive feature. Shared entry points and
// stores such as server.go and http.go name the individual sites below.
var fileOwners = filesByOwner([]ownershipGroup{
	{"T1589", android, "SecretAnswer.java SecureStore.java"},
	{"T1589", device, "WaitingStream.swift"},
	{"T1589", pad, "Pairing.swift SecretFields.swift"},
	{"T1589", "ios/Jevons", "PadToken.swift"},
	{"T1589", bundle, "pairing.luau secrets.luau"},
	{"T1589", service, "keychain.go secretcards.go registry.go"},
	{"T1590", android, "HostFiles.java Media.java MediaRequests.java Screenshots.java SharedFiles.java"},
	{"T1590", device, "ContentReceiver.swift HostFiles.swift Media.swift MediaPickers.swift"},
	{"T1590", pad, "ImageCache.swift"},
	{"T1590", bundle, "exchange.luau picture.luau replyimages.luau"},
	{"T1590", service, "attachments.go picturecrop.go picturesend.go replyimages.go t3attachments.go"},
	// Camera watch (docs/design/camera-watch.md): pictures a device takes, as its own rows.
	{"T1590", android, "CameraNode.java TextReader.java"},
	{"T1590", bundle, "watch.luau"},
	{"T1590", service, "camerawatch.go"},
	{"T1590", cli, "cameralook.go"},
	{"T1591", android, "ApkUpdate.java BundleFollow.java BusyState.java"},
	{"T1591", device, "BusyState.swift"},
	{"T1591", pad, "BundleFollow.swift"},
	{"T1591", "internal/padmod", "bundle.go"},
	{"T1591", service, "apk.go bundlewatch.go dictationtime.go"},
	{"T1592", android, "CarMic.java DirectRecognition.java DirectVoice.java HostedSpeech.java Mic.java SavedClips.java Speech.java Takes.java"},
	{"T1592", device, "DirectVoice.swift HostedRecognition.swift SavedClips.swift"},
	{"T1592", bundle, "ears.luau learned.luau phrase.luau practice.luau providers.luau sounds.luau soundturn.luau teach.luau voice.luau voicebudget.luau voicecmd.luau"},
	{"T1592", service, "credential.go heard.go padvoice.go practice.go recognition.go recognition_learning.go voice.go voicebudget.go voicefacts.go warm.go"},
	{"T1592", cli, "macmic_darwin.go"},
	{"T1593", android, "LiveLocation.java LocalWifi.java RegionWatch.java"},
	{"T1593", pad, "LocationReader.swift NativeMap.swift"},
	{"T1593", bundle, "geofence.luau inverterwifi.luau liveloc.luau nearhome.luau nearing.luau"},
	{"T1593", service, "location.go location_request.go location_view.go near_home.go wifi.go"},
	{"T1593", cli, "location.go"},
	{"T1593", "relay", "relay.js serve.mjs worker.js"},
	{"T1593", "relay/client", "page.js"},
	{"T1594", android, "ActivityRequests.java DisplayList.java MapNode.java PadViews.java PointerGesture.java StateHolds.java TypedText.java UiTiming.java"},
	{"T1594", pad, "StateHolds.swift ViewTree.swift"},
	{"T1594", "ios/Jevons", "SceneModel.swift"},
	{"T1594", bundle, "buttons.luau calendar.luau clock.luau compose.luau contents.luau crop.luau deeplink.luau held.luau highlight.luau inbound.luau intoview.luau linkmenu.luau markdown.luau onscreen.luau overlay.luau shown.luau state.luau theme.luau viewstate.luau"},
	{"T1594", cli, "padview.go"},
	{"T1594", service, "padview.go"},
	{"T1595", android, "AudioSession.java Bluetooth.java HostSurface.java MainActivity.java MendedLink.java Notifications.java Speaker.java SystemUi.java WaitingLink.java WakeEars.java WakeService.java"},
	{"T1595", device, "AlertWake.swift ApsEnvironment.swift Audio.swift DeviceFacts.swift DeviceHost.swift HostSurface.swift Notifications.swift"},
	{"T1595", "ios/Jevons", "JevonsApp.swift"},
	{"T1595", bundle, "active.luau alerted.luau car.luau carchime.luau nowplaying.luau system.luau tesla.luau wakedrive.luau"},
	{"T1595", service, "carhistory.go carlow.go carplan.go teslacar.go wake.go wake_provider.go"},
	{"T1595", cli, "devices.go"},
	{"T1596", android, "ConversationService.java LegacyJournal.java"},
	{"T1596", bundle, "acknowledge.luau chat.luau chat_events.luau doubts.luau park.luau reactions.luau topicpush.luau topics.luau transcript.luau turn.luau"},
	{"T1596", "internal/conversation", "chat.go queue.go transport.go"},
	{"T1596", service, "answers.go commandnotes.go contexttopics.go editnote.go journal.go landings.go messages.go migrate_answers.go parkeddrafts.go questions.go reactions.go redeliver.go remembered.go topiclinks.go topicorder.go topics.go try.go"},
	{"T1597", android, "ExitReporter.java"},
	{"T1597", device, "ModuleLeftovers.swift"},
	{"T1597", bundle, "settings.luau"},
	{"T1597", service, "applinks.go carconfig.go cars.go padsettings.go"},
	{"T1597", "internal/cmd/tesla-auth", "main.go reconcile.go"},
	{"T1598", bundle, "decide.luau outbound.luau owner.luau stepup.luau"},
	{"T1598", pad, "StepUpChallenge.swift"},
	{"T1598", service, "outbound.go outbound_wire.go ownerwords.go stepup.go stepup_attest.go stepup_revoked.go stepup_wire.go"},
	{"T1598", cli, "stepup.go"},
	{"T1599", bundle, "applets.luau applink.luau devices.luau games.luau links.luau openlink.luau padopen.luau play.luau terminal.luau"},
	{"T1599", service, "appletruns.go applets.go browse.go browse_darwin.go openurl.go padshow.go play.go revoke.go revokerequests.go terminal.go terminal_darwin.go terminal_destructive.go"},
	{"T1599", cli, "applet.go"},
	{"T1599", "applets", "beeper.luau"},
	{"T1600", android, "HostLog.java"},
	{"T1600", device, "HostLog.swift"},
	{"T1600", bundle, "drawings.luau icons.luau machine.luau notices.luau targets.luau topicart.luau topicnotice.luau usage.luau usagetrend.luau waitnotice.luau"},
	{"T1600", service, "localops.go logfile.go logfile_darwin.go logfile_other.go logsafe.go machine.go machinehistory.go memory.go notice_peer_linux.go notice_socket.go notices.go padfaults.go padmessage.go planusage.go presence.go repoicons.go topicart.go topicart.py topicdrawings.go vellumlinks.go why.go"},
	{"T1600", cli, "mcp.go mcp_parent_other.go mcp_publish.go mcp_tools.go"},
	{"T1601", service, "commentary.go reviewcards.go"},
	{"T1642", bundle, "owner_call.luau"},
	{"T1642", service, "owner_call.go"},
	// Common boundary plumbing is itself part of the census's enforcement.
	{"T1602", android, "DeviceSync.java PipeClient.java ServiceTables.java"},
	{"T1602", "android/app/src/main/cpp", "vm.cpp"},
	{"T1602", bundle, "facts.luau json.luau"},
	{"T1602", pad, "DeviceSync.swift PadChannels.h PadReplica.swift PadRuntime.swift"},
	{"T1602", "ios/Jevons", "DaemonClient.swift"},
	{"T1602", service, "channels.go holds.go redact.go sync.go"},
	{"T1602", "internal/webpad/app", "vm.js"},
	{"T1602", "internal/webpad/luau", "bridge.cpp"},
})

var siteOwners = map[site]string{
	// The packaged release's default home (packaged.go, on master only).
	{cli + "/packaged.go", "settings", "packaged", `os.Getenv("JEVONS_HOME")`}:                                                         "T1597",
	{cli + "/packaged.go", "settings", "packaged", `os.Setenv("JEVONS_HOME")`}:                                                         "T1597",
	{cli + "/packaged.go", "file", "packaged", "os.Mkdir(root)"}:                                                                       "T1591",
	{cli + "/main.go", "settings", "local", `os.Getenv("JEVONS_HOME")`}:                                                                "T1597",
	{file: cli + "/mcp.go", symbol: "readLaunchAgent"}:                                                                                 "T1597",
	{cli + "/mcp.go", "settings", "mcpMain", `os.Setenv("JEVONS_HOME")`}:                                                               "T1597",
	{service + "/terminal_darwin.go", "settings", "cmuxCall", `os.Getenv("HOME")`}:                                                     "T1597",
	{bundle + "/facts.luau", "state-field", "-", "local settings"}:                                                                     "T1597",
	{bundle + "/facts.luau", "state-field", "-", "local setting_heard"}:                                                                "T1597",
	{bundle + "/facts.luau", "state-field", "-", "local unkept"}:                                                                       "T1597",
	{bundle + "/turn.luau", "bridge", "-", "facts . setting"}:                                                                          "T1597",
	{bundle + "/turn.luau", "bridge", "-", "facts . set_setting"}:                                                                      "T1597",
	{bundle + "/topics.luau", "state-field", "-", "local strip_order"}:                                                                 "T1594",
	{bundle + "/chat.luau", "messaging", "-", `exchange . request ("POST")`}:                                                           "T1590",
	{service + "/holds.go", "state-field", "-", "given struct {  Completed map[string]bool }"}:                                         "T1599",
	{android + "/PadSession.java", "file", "-", ") . listFiles ("}:                                                                     "T1591",
	{android + "/PadSession.java", "file", "-", "File . createTempFile ( \"bundle-\""}:                                                 "T1591",
	{android + "/PadSession.java", "file", "-", "SharedPreferences"}:                                                                   "T1597",
	{android + "/PadSession.java", "file", "-", "context . getSharedPreferences ( \"jevons_preferences\""}:                             "T1597",
	{android + "/PadSession.java", "file", "-", "file . Files . move"}:                                                                 "T1591",
	{android + "/PadSession.java", "file", "-", "file . Files . newInputStream"}:                                                       "T1591",
	{android + "/PadSession.java", "file", "-", "file . Files . write"}:                                                                "T1591",
	{android + "/PadSession.java", "file", "-", "file . delete ("}:                                                                     "T1591",
	{android + "/PadSession.java", "file", "-", "io . FileOutputStream ( file"}:                                                        "T1591",
	{android + "/PadSession.java", "file", "-", "next . delete ("}:                                                                     "T1591",
	{android + "/PadSession.java", "file", "-", "old . delete ("}:                                                                      "T1591",
	{android + "/PadSession.java", "messaging", "-", "http . newCall ( request . method ( method , payload ) . build ( )"}:             "T1602",
	{android + "/PadSession.java", "messaging", "-", "http . newCall ( requestBuilder ( \"/v1/pad/bundle\" ) . build ( )"}:             "T1591",
	{android + "/PadSession.java", "messaging", "-", "http . newCall ( requestBuilder ( path ) . get ( ) . build ( )"}:                 "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < Integer , PendingTimer >"}:                                               "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < Long , Watching >"}:                                                      "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < String , Boolean >"}:                                                     "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < String , Integer >"}:                                                     "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < String , Long >"}:                                                        "T1602",
	{android + "/PadSession.java", "state-field", "-", "Map < String , Object >"}:                                                      "T1602",
	{cli + "/connect.go", "command", "connectInBrowser", "exec.Command(\"/usr/bin/open\", address)"}:                                   "T1602",
	{cli + "/main.go", "effect", "local", "Revoke"}:                                                                                    "T1599",
	{cli + "/main.go", "messaging", "local", "net.Listen(\"tcp\")"}:                                                                    "T1602",
	{cli + "/main.go", "messaging", "serve", "http.Server.Serve(ln)"}:                                                                  "T1602",
	{bundle + "/applets.luau", "state-field", "-", "local order"}:                                                                      "T1594",
	{bundle + "/applets.luau", "state-field", "-", "local rows"}:                                                                       "T1594",
	{bundle + "/applets.luau", "state-field", "-", "local written"}:                                                                    "T1594",
	{bundle + "/applink.luau", "state-field", "-", "local accounts"}:                                                                   "T1597",
	{bundle + "/applink.luau", "state-field", "-", "local launchable"}:                                                                 "T1597",
	{bundle + "/chat.luau", "bridge", "-", "exchange . request"}:                                                                       "T1590",
	{bundle + "/chat.luau", "bridge", "-", "host . field"}:                                                                             "T1594",
	{bundle + "/chat.luau", "bridge", "-", "host . latest_screenshot"}:                                                                 "T1590",
	{bundle + "/chat.luau", "bridge", "-", "host . measure_text"}:                                                                      "T1594",
	{bundle + "/chat.luau", "state-field", "-", "linkmenu . box"}:                                                                      "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local diff_shown"}:                                                                    "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local drawn"}:                                                                         "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local fitted"}:                                                                        "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local focus_pending"}:                                                                 "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local machine"}:                                                                       "T1600",
	{bundle + "/chat.luau", "state-field", "-", "local place"}:                                                                         "T1593",
	{bundle + "/chat.luau", "state-field", "-", "local place_ask"}:                                                                     "T1593",
	{bundle + "/chat.luau", "state-field", "-", "local shared_in"}:                                                                     "T1590",
	{bundle + "/chat.luau", "state-field", "-", "local slide"}:                                                                         "T1594",
	{bundle + "/chat.luau", "state-field", "-", "local stamped"}:                                                                       "T1590",
	{bundle + "/chat.luau", "state-field", "-", "local usage"}:                                                                         "T1600",
	{bundle + "/ears.luau", "settings", "-", "facts . set_setting (WOKE)"}:                                                             "T1597",
	{bundle + "/ears.luau", "settings", "-", "facts . setting (WOKE)"}:                                                                 "T1597",
	{bundle + "/facts.luau", "file", "-", "host . pref (pref)"}:                                                                        "T1597",
	{bundle + "/facts.luau", "file", "-", "host . set_pref (pref)"}:                                                                    "T1597",
	{bundle + "/games.luau", "effect", "-", "host . open"}:                                                                             "T1595",
	{bundle + "/imagemenu.luau", "bridge", "-", "host . save_image"}:                                                                   "T1590",
	{bundle + "/imagemenu.luau", "effect", "-", "host . after"}:                                                                        "T1590",
	{bundle + "/jevons.luau", "bridge", "-", "host . apk_update"}:                                                                      "T1591",
	{bundle + "/jevons.luau", "bridge", "-", "host . cancel_notification"}:                                                             "T1591",
	{bundle + "/jevons.luau", "bridge", "-", "host . field"}:                                                                           "T1594",
	{bundle + "/jevons.luau", "bridge", "-", "host . notify"}:                                                                          "T1591",
	{bundle + "/jevons.luau", "bridge", "-", "host . pad_state"}:                                                                       "T1591",
	{bundle + "/jevons.luau", "bridge", "-", "host . retry"}:                                                                           "T1602",
	{bundle + "/jevons.luau", "effect", "-", "host . open"}:                                                                            "T1595",
	{bundle + "/jevons.luau", "state-field", "-", "S . settings"}:                                                                      "T1594",
	{bundle + "/jevons.luau", "state-field", "-", "S . settings . child"}:                                                              "T1594",
	{bundle + "/jevons.luau", "state-field", "-", "local app"}:                                                                         "T1602",
	{bundle + "/jevons.luau", "state-field", "-", "local controls"}:                                                                    "T1594",
	{bundle + "/jevons.luau", "state-field", "-", "local declared"}:                                                                    "T1595",
	{bundle + "/jevons.luau", "state-field", "-", "local events"}:                                                                      "T1602",
	{bundle + "/jevons.luau", "state-field", "-", "local last_conditions"}:                                                             "T1595",
	{bundle + "/jevons.luau", "state-field", "-", "local reactions"}:                                                                   "T1596",
	{bundle + "/pairing.luau", "effect", "-", "host . unpair"}:                                                                         "T1599",
	{bundle + "/play.luau", "state-field", "-", "local installed"}:                                                                     "T1594",
	{bundle + "/soundturn.luau", "effect", "-", "host . play_audio"}:                                                                   "T1595",
	{bundle + "/terminal.luau", "state-field", "-", "local COMPLETED_ANSWERS"}:                                                         "T1594",
	{bundle + "/terminal.luau", "state-field", "-", "local blocks"}:                                                                    "T1594",
	{bundle + "/terminal.luau", "state-field", "-", "local bound"}:                                                                     "T1594",
	{bundle + "/terminal.luau", "state-field", "-", "local latest"}:                                                                    "T1594",
	{bundle + "/terminal.luau", "state-field", "-", "local runs"}:                                                                      "T1594",
	{bundle + "/topics.luau", "state-field", "-", "local last_status"}:                                                                 "T1595",
	{bundle + "/topics.luau", "state-field", "-", "local notice"}:                                                                      "T1600",
	{bundle + "/voice.luau", "file", "-", "host . pref (NETWORK_PREF)"}:                                                                "T1597",
	{bundle + "/voice.luau", "file", "-", "host . pref (OLD_OUTPUT_MUTE)"}:                                                             "T1597",
	{bundle + "/voice.luau", "file", "-", "host . set_pref (OLD_OUTPUT_MUTE)"}:                                                         "T1597",
	{bundle + "/voice.luau", "settings", "-", "facts . set_setting (def . pref)"}:                                                      "T1597",
	{bundle + "/voice.luau", "settings", "-", "facts . set_setting (name)"}:                                                            "T1597",
	{bundle + "/voice.luau", "settings", "-", "facts . setting (name)"}:                                                                "T1597",
	{bundle + "/voice.luau", "settings", "-", "facts . setting_at (def . pref)"}:                                                       "T1597",
	{service + "/actions.go", "dispatch", "(*session).perform", "/v1/thread/edit"}:                                                     "T1596",
	{service + "/actions.go", "dispatch", "(*session).perform", "/v1/thread/send"}:                                                     "T1596",
	{service + "/actions.go", "dispatch", "(*session).perform", "POST /v1/thread/attachment"}:                                          "T1590",
	{service + "/actions.go", "dispatch", "(*session).perform", "POST /v1/thread/attachment/crop"}:                                     "T1590",
	{service + "/actions.go", "dispatch", "(*session).perform", "POST /v1/thread/attachment/discard"}:                                  "T1590",
	{service + "/actions.go", "dispatch", "(*session).perform", "POST /v1/thread/edit"}:                                                "T1596",
	{service + "/actions.go", "dispatch", "(*session).perform", "POST /v1/thread/send"}:                                                "T1596",
	{service + "/actions.go", "dispatch", "(*session).speech", "/v1/speech/sample"}:                                                    "T1590",
	{service + "/actions.go", "dispatch", "requestable", "POST /v1/speech"}:                                                            "T1592",
	{service + "/actions.go", "dispatch", "requestable", "POST /v1/speech/sample"}:                                                     "T1590",
	{service + "/actions.go", "dispatch", "requestable", "POST /v1/thread/attachment"}:                                                 "T1590",
	{service + "/actions.go", "dispatch", "requestable", "POST /v1/thread/attachment/crop"}:                                            "T1590",
	{service + "/actions.go", "dispatch", "requestable", "POST /v1/thread/attachment/discard"}:                                         "T1590",
	{service + "/chat.sql", "schema-table", "-", "ack"}:                                                                                "T1590",
	{service + "/chat.sql", "schema-table", "-", "conversation"}:                                                                       "T1590",
	{service + "/chat.sql", "schema-table", "-", "voice_settings"}:                                                                     "T1590",
	{service + "/heard.go", "messaging", "ControlHeard", "localRequest"}:                                                               "T1595",
	{service + "/holds.go", "state-field", "-", "given struct {  Holds []holdRow }"}:                                                   "T1594",
	{service + "/holds.go", "state-field", "-", "given struct {  Lifted []liftedRow }"}:                                                "T1594",
	{service + "/holds.go", "state-field", "-", "given struct {  Problems map[string]string }"}:                                        "T1594",
	{service + "/holds.go", "state-field", "-", "wakeKind struct {  Facts []string }"}:                                                 "T1594",
	{service + "/holds.go", "state-field", "-", "wakeKinds"}:                                                                           "T1594",
	{service + "/http.go", "file", "(*session).Close", "os.RemoveAll(l.pictureDir)"}:                                                   "T1590",
	{service + "/http.go", "messaging", "(*session).allow", "http.Header.Get(tokenHeader)"}:                                            "T1589",
	{service + "/http.go", "messaging", "(*session).pipe", "http.Header.Get(replicaHeader)"}:                                           "T1602",
	{service + "/http.go", "messaging", "(*session).serveChat", "http.Header.Get(clientHeader)"}:                                       "T1602",
	{service + "/http.go", "messaging", "(*session).sync", "http.Header.Get(tablesHeader)"}:                                            "T1602",
	{service + "/http.go", "messaging", "(*session).sync", "http.Header.Get(waitHeader)"}:                                              "T1602",
	{service + "/http.go", "pipe-kind", "(*session).pipe", "mic"}:                                                                      "T1592",
	{service + "/http.go", "pipe-kind", "(*session).pipe", "words"}:                                                                    "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  aheadLogged map[string]int }"}:                                       "T1600",
	{service + "/http.go", "state-field", "-", "session struct {  artWritten map[string]string }"}:                                     "T1600",
	{service + "/http.go", "state-field", "-", "session struct {  asking map[string]bool }"}:                                           "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  briefRows []record }"}:                                               "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  capsWritten map[string]string }"}:                                    "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  cardImages []string }"}:                                              "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  cardImagesRefused []string }"}:                                       "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  checking map[string]int64 }"}:                                        "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  deviceColumns map[string]map[string]bool }"}:                         "T1602",
	{service + "/http.go", "state-field", "-", "session struct {  drawingProblems map[string]bool }"}:                                  "T1600",
	{service + "/http.go", "state-field", "-", "session struct {  known map[string]string }"}:                                          "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  listen *listen }"}:                                                   "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  loggedOnce map[string]struct{} }"}:                                   "T1600",
	{service + "/http.go", "state-field", "-", "session struct {  messageImages []string }"}:                                           "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  messages []record }"}:                                                "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  observedSchema sqlpipe.SchemaVersion }"}:                             "T1602",
	{service + "/http.go", "state-field", "-", "session struct {  observedWishes map[string]int64 }"}:                                  "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  padFaults map[string]*padFault }"}:                                   "T1600",
	{service + "/http.go", "state-field", "-", "session struct {  questions map[string]questionSet }"}:                                 "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  refusedSpecialistChoices map[string]bool }"}:                         "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  replyOver []string }"}:                                               "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  replyRefused []string }"}:                                            "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  replySrcs []string }"}:                                               "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  replyWritten map[string]string }"}:                                   "T1590",
	{service + "/http.go", "state-field", "-", "session struct {  retiredListens []string }"}:                                          "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  seen map[string]any }"}:                                              "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  sendRetry map[string]sendRetry }"}:                                   "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  sentTopics map[string]sentTopic }"}:                                  "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  speaking map[string]bool }"}:                                         "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  specialistWrites map[string]*threadWrite }"}:                         "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  topicFixes map[string]*string }"}:                                    "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  topicNames map[string]string }"}:                                     "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  topics []record }"}:                                                  "T1596",
	{service + "/http.go", "state-field", "-", "session struct {  voice record }"}:                                                     "T1592",
	{service + "/http.go", "state-field", "-", "session struct {  wroteTopics map[string]string }"}:                                    "T1596",
	{service + "/http.go", "state-field", "-", "threadWrite struct {  wrote map[string]string }"}:                                      "T1596",
	{service + "/play.go", "settings", "spyderAddr", "os.Getenv(\"SPYDER_ADDR\")"}:                                                     "T1597",
	{service + "/server.go", "messaging", "(*Server).authorized", "http.Header.Get(clientHeader)"}:                                     "T1602",
	{service + "/server.go", "route", "Open", "GET /v1/deployment/dictation s.deploymentDictation"}:                                    "T1591",
	{service + "/server.go", "route", "Open", "GET /v1/pad/alert s.alert"}:                                                             "T1595",
	{service + "/server.go", "route", "Open", "GET /v1/pad/apk/{hash} inline"}:                                                         "T1591",
	{service + "/server.go", "route", "Open", "GET /v1/pad/bundle inline"}:                                                             "T1591",
	{service + "/server.go", "route", "Open", "GET /v1/status s.authorized"}:                                                           "T1595",
	{service + "/server.go", "route", "Open", "GET /v1/thread/attachment s.attachment"}:                                                "T1590",
	{service + "/server.go", "route", "Open", "POST /v1/location/create s.locationCreate"}:                                             "T1593",
	{service + "/server.go", "route", "Open", "POST /v1/voice/context s.dictationContext"}:                                             "T1592",
	{service + "/server.go", "route", "Open", "POST /v1/voice/credential s.credential"}:                                                "T1592",
	{service + "/server.go", "route", "Open", "POST /v1/voice/dictation s.dictation"}:                                                  "T1592",
	{service + "/server.go", "route", "Open", "POST /v1/wifi/credential s.wifiCredential"}:                                             "T1593",
	{service + "/server.go", "route", "Open", "POST /v1/wifi/network s.wifiNetwork"}:                                                   "T1593",
	{service + "/server.go", "state-field", "-", "Config struct {  AppAccounts map[string]string `json:\"app_accounts,omitempty\"` }"}: "T1597",
	{service + "/server.go", "state-field", "-", "Config struct {  PlayDevices map[string]string `json:\"play_devices,omitempty\"` }"}: "T1597",
	{service + "/server.go", "state-field", "-", "Config struct {  RevokeDevices []string `json:\"revoke_devices,omitempty\"` }"}:      "T1599",
	{service + "/server.go", "state-field", "-", "Config struct {  StepUpDevices []string `json:\"step_up_devices,omitempty\"` }"}:     "T1598",
	{service + "/server.go", "state-field", "-", "Config struct {  TerminalDevices []string `json:\"terminal_devices,omitempty\"` }"}:  "T1597",
	{service + "/server.go", "state-field", "-", "Config struct {  WifiDevices []string `json:\"wifi_devices,omitempty\"` }"}:          "T1593",
	{service + "/server.go", "state-field", "-", "Server struct {  byID map[string]receipt }"}:                                         "T1596",
	{service + "/server.go", "state-field", "-", "Server struct {  drawingFaults sync.Map }"}:                                          "T1600",
	{service + "/server.go", "state-field", "-", "Server struct {  pictureSlots map[string]*pictureSlot }"}:                            "T1590",
	{service + "/server.go", "state-field", "-", "Server struct {  receipts map[string]receipt }"}:                                     "T1596",
	{service + "/server.go", "state-field", "-", "Server struct {  redeliver map[string]sendRetry }"}:                                  "T1596",
	{service + "/server.go", "state-field", "-", "Server struct {  revoked sync.Map }"}:                                                "T1599",
	{service + "/server.go", "state-field", "-", "Server struct {  sessions map[string]*session }"}:                                    "T1602",
	{service + "/server.go", "state-field", "-", "Server struct {  speakers sync.Map }"}:                                               "T1592",
	{service + "/server.go", "state-field", "-", "Server struct {  specialistPages sync.Map }"}:                                        "T1596",
	{service + "/server.go", "state-field", "-", "Server struct {  specialistReceipts map[string]map[string]receipt }"}:                "T1596",
	{service + "/server.go", "state-field", "-", "Server struct {  told meterLog }"}:                                                   "T1592",
	{service + "/server.go", "state-field", "-", "Server struct {  vouched sync.Map }"}:                                                "T1602",
	{service + "/server.go", "state-field", "-", "receipt struct {  Pictures []string `json:\",omitempty\"` }"}:                        "T1590",
	{service + "/server.go", "state-field", "-", "settings struct {  Voice record }"}:                                                  "T1597",
	{service + "/server.go", "state-field", "-", "usage struct {  Crossed map[string]int `json:\",omitempty\"` }"}:                     "T1592",
	{service + "/server.go", "state-field", "-", "usage struct {  Grants map[string]*heldGrant `json:\",omitempty\"` }"}:               "T1592",
	{service + "/server.go", "state-field", "-", "usage struct {  Keys map[string]issuedKey `json:\",omitempty\"` }"}:                  "T1592",
	{service + "/server.go", "state-field", "-", "usage struct {  RaiseSeen map[string]int64 `json:\",omitempty\"` }"}:                 "T1600",
	{service + "/server.go", "state-field", "-", "usage struct {  Raised map[string]int64 `json:\",omitempty\"` }"}:                    "T1592",
	{service + "/server.go", "state-field", "-", "usage struct {  Reached map[string]int64 `json:\",omitempty\"` }"}:                   "T1592",
	{service + "/server.go", "state-field", "-", "usage struct {  Signs map[string]runawaySign `json:\",omitempty\"` }"}:               "T1600",
	{service + "/server.go", "state-field", "-", "usage struct {  SpokeAt []int64 `json:\",omitempty\"` }"}:                            "T1600",
	{service + "/server.go", "state-field", "-", "usage struct {  Waived map[string]waivedGrant `json:\",omitempty\"` }"}:              "T1592",
	{service + "/tailnet.go", "messaging", "caller", "http.Header.Get(\"X-Forwarded-For\")"}:                                           "T1589",
	{service + "/tailnet.go", "messaging", "nativeRequest", "http.Header.Get(\"Content-Type\")"}:                                       "T1589",
	{service + "/tailnet.go", "messaging", "nativeRequest", "http.Header.Get(\"Origin\")"}:                                             "T1589",
	{service + "/tailnet.go", "messaging", "nativeRequest", "http.Header.Get(\"Sec-Fetch-Site\")"}:                                     "T1589",
	{service + "/tailnet.go", "messaging", "nativeRequest", "http.Header.Get(clientHeader)"}:                                           "T1589",
	{service + "/tailnet.go", "state-field", "whois", "whois struct {  Tags []string }"}:                                               "T1589",
	{service + "/terminal_darwin.go", "settings", "openOnMac", "os.Environ()"}:                                                         "T1597",
	{pad + "/PadRuntime.swift", "file", "-", "UserDefaults"}:                                                                           "T1597",
	{pad + "/PadRuntime.swift", "state-field", "-", "var lastStatus : [ String :"}:                                                     "T1595",
	{pad + "/PadSchema.h", "database", "-", "sqlite3_exec ( db"}:                                                                       "T1602",
	{pad + "/PadSchema.h", "database", "-", "sqlite3_open ( \":memory:\""}:                                                             "T1602",
}
