// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <CoreFoundation/CoreFoundation.h>
#include <libproc.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

// Whether a process other than ours is recording from the Mac's microphone
// (kAudioProcessPropertyIsRunningInput, macOS 14.2 and later), and which: its
// bundle identifier, or its name when it has none. Returns 1 for one, 0 for
// none, and -1 when the system does not list audio processes, when the caller
// falls back to the devices (jevonsDevicesRecording).
static int jevonsProcessRecording(int self, const char *skip, char *name, int nameLen) {
	AudioObjectPropertyAddress list = {kAudioHardwarePropertyProcessObjectList,
		kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
	UInt32 size = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &list, 0, NULL, &size) != 0) {
		return -1;
	}
	AudioObjectID *ids = malloc(size ? size : 1);
	if (ids == NULL) {
		return -1;
	}
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &list, 0, NULL, &size, ids) != 0) {
		free(ids);
		return -1;
	}
	int found = 0;
	int count = (int)(size / sizeof(AudioObjectID));
	for (int i = 0; i < count && !found; i++) {
		UInt32 running = 0, pid = 0, width = sizeof(UInt32);
		AudioObjectPropertyAddress input = {kAudioProcessPropertyIsRunningInput,
			kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		if (AudioObjectGetPropertyData(ids[i], &input, 0, NULL, &width, &running) != 0 || !running) {
			continue;
		}
		AudioObjectPropertyAddress pidAddr = {kAudioProcessPropertyPID,
			kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		width = sizeof(UInt32);
		AudioObjectGetPropertyData(ids[i], &pidAddr, 0, NULL, &width, &pid);
		if ((int)pid == self) {
			continue;
		}
		char bundle[256] = "";
		CFStringRef id = NULL;
		width = sizeof(id);
		AudioObjectPropertyAddress bundleAddr = {kAudioProcessPropertyBundleID,
			kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		if (AudioObjectGetPropertyData(ids[i], &bundleAddr, 0, NULL, &width, &id) == 0 && id != NULL) {
			CFStringGetCString(id, bundle, sizeof(bundle), kCFStringEncodingUTF8);
			CFRelease(id);
		}
		// skip is a newline-separated list of bundle identifier prefixes.
		int skipped = 0;
		if (bundle[0] != '\0') {
			const char *p = skip;
			while (*p && !skipped) {
				const char *end = strchr(p, '\n');
				size_t n = end ? (size_t)(end - p) : strlen(p);
				if (n > 0 && strncmp(bundle, p, n) == 0) {
					skipped = 1;
				}
				p += n + (end ? 1 : 0);
			}
		}
		if (skipped) {
			continue;
		}
		if (bundle[0] != '\0') {
			strncpy(name, bundle, nameLen - 1);
		} else if (pid == 0 || proc_name((int)pid, name, nameLen) <= 0) {
			strncpy(name, "unknown", nameLen - 1);
		}
		name[nameLen - 1] = '\0';
		found = 1;
	}
	free(ids);
	return found;
}

// Whether any input device is running for some process: the fallback where
// processes are not listed. It cannot tell ours from another's.
static int jevonsDevicesRecording(void) {
	AudioObjectPropertyAddress devices = {kAudioHardwarePropertyDevices,
		kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
	UInt32 size = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &devices, 0, NULL, &size) != 0) {
		return -1;
	}
	AudioObjectID *ids = malloc(size ? size : 1);
	if (ids == NULL) {
		return -1;
	}
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &devices, 0, NULL, &size, ids) != 0) {
		free(ids);
		return -1;
	}
	int running = 0;
	int count = (int)(size / sizeof(AudioObjectID));
	for (int i = 0; i < count && !running; i++) {
		AudioObjectPropertyAddress streams = {kAudioDevicePropertyStreams,
			kAudioObjectPropertyScopeInput, kAudioObjectPropertyElementMain};
		UInt32 streamSize = 0;
		if (AudioObjectGetPropertyDataSize(ids[i], &streams, 0, NULL, &streamSize) != 0 || streamSize == 0) {
			continue;
		}
		UInt32 on = 0, width = sizeof(UInt32);
		AudioObjectPropertyAddress somewhere = {kAudioDevicePropertyDeviceIsRunningSomewhere,
			kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		if (AudioObjectGetPropertyData(ids[i], &somewhere, 0, NULL, &width, &on) == 0 && on) {
			running = 1;
		}
	}
	free(ids);
	return running;
}
*/
import "C"

import (
	"errors"
	"os"
	"path"
	"strings"
	"unsafe"

	"github.com/marcelocantos/jevons/internal/service"
)

// macMicSkip is the bundle identifier prefixes whose recording is never the
// owner dictating to something else: Jevons's own apps (the Mac pad and the
// lab), and the system's own listeners (Siri's speech daemons), which hold
// the microphone for reasons of their own.
var macMicSkip = []string{
	"com.canticode.",
	"com.apple.CoreSpeech",
	"com.apple.assistantd",
	"com.apple.corespeechd",
	"com.apple.audiomxd",
	"com.apple.controlcenter",
	"com.apple.cmio.",
}

// probeMacMic says whether an app other than this one has the Mac's
// microphone open (service.UseMacMic polls it).
func probeMacMic() (service.MacMicReading, error) {
	skip := C.CString(strings.Join(macMicSkip, "\n"))
	defer C.free(unsafe.Pointer(skip))
	var name [256]C.char
	switch C.jevonsProcessRecording(C.int(os.Getpid()), skip, &name[0], C.int(len(name))) {
	case 1:
		return service.MacMicReading{Active: true, App: macMicAppName(C.GoString(&name[0]))}, nil
	case 0:
		return service.MacMicReading{}, nil
	}
	switch C.jevonsDevicesRecording() {
	case 1:
		return service.MacMicReading{Active: true}, nil
	case 0:
		return service.MacMicReading{}, nil
	}
	return service.MacMicReading{}, errors.New("CoreAudio did not answer")
}

// macMicAppName is what the owner calls the app: its name when it is one that
// dictates, else the last part of its bundle identifier.
func macMicAppName(id string) string {
	switch {
	case strings.HasPrefix(id, "com.electron.wispr-flow"):
		return "Wispr Flow"
	case strings.HasPrefix(id, "com.apple.") && strings.Contains(id, "Dictation"):
		return "Dictation"
	}
	return path.Base(strings.ReplaceAll(id, ".", "/"))
}
