// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Item struct {
	Position                                                                int
	ItemID, MessageID, CreatedBy, Type, Status, Text, RunID, SourceThreadID string
	TextTruncated                                                           bool
	UpdatedAt                                                               time.Time
	// Attachments is what a thread read says was sent with the message.
	// Empty when the read does not include them.
	Attachments []Attachment
}

// Attachment is one thing sent with a message.
type Attachment struct {
	Type, ID, Name, MimeType string
	// ContextID is what the message's text calls it (t3-context://…).
	ContextID string
}
type Page struct {
	Thread struct {
		ThreadID, Title, ActiveRunID string
		UpdatedAt                    time.Time
		PendingRequestCount          int
	}
	Items           []Item
	EarlierPosition *int
}
type Receipt struct{ MessageID, Delivery string }

func (c *Client) Read(ctx context.Context, thread string) (Page, error) {
	return c.read(ctx, thread, nil, false)
}

// ReadEarlier is Read, from before when it is set, with the message text
// intact. A picture send has no retry key, so a later attempt looks here
// for the message the first attempt already landed.
func (c *Client) ReadEarlier(ctx context.Context, thread string, before *int) (Page, error) {
	return c.read(ctx, thread, before, false)
}

// OutgoingImage is one image already uploaded, named for the send.
type OutgoingImage struct {
	ID, Name, MimeType string
	SizeBytes          int
}

// PrepareImageUpload asks for an address to post one image's bytes.
func (c *Client) PrepareImageUpload(ctx context.Context, name, mime string, size int) (id, relative string, err error) {
	var out struct {
		AttachmentID string `json:"attachmentId"`
		RelativeURL  string `json:"relativeUrl"`
	}
	err = c.CallTool(ctx, "t3_attachment_prepare_upload", map[string]any{
		"upload": map[string]any{"type": "image", "name": name, "mimeType": mime, "sizeBytes": size},
	}, &out)
	if err != nil {
		return "", "", err
	}
	if out.AttachmentID == "" || out.RelativeURL == "" {
		return "", "", errors.New("the image upload was not prepared")
	}
	return out.AttachmentID, out.RelativeURL, nil
}

// KeyedAttachmentSend turns on the request id for attachment sends. The
// installed T3 refuses the whole call when given one ("Unknown argument
// \"clientRequestId\"", 2026-12-18), so it is off until the keyed T3 build
// (t3plus/keyed-attachment-send) is installed. Then set it true: a picture
// message gets the same id form as a text one (…:thread-send:jevons-pad-…).
// There is deliberately no fallback that retries without it.
const KeyedAttachmentSend = false

// SendAttachments sends images already uploaded, with the text, as one
// message. requestID is the name a text send of the same message uses; it
// goes to T3 only with KeyedAttachmentSend. Without it a second call is a
// second message, and the caller proves delivery by upload id
// (picturesend.go).
func (c *Client) SendAttachments(ctx context.Context, thread, requestID, body string, images []OutgoingImage) (Receipt, error) {
	var result Receipt
	if thread == "" || len(images) == 0 {
		return result, errors.New("incomplete message")
	}
	atts := make([]map[string]any, 0, len(images))
	for _, img := range images {
		atts = append(atts, map[string]any{
			"type": "image", "id": img.ID, "name": img.Name, "mimeType": img.MimeType, "sizeBytes": img.SizeBytes,
		})
	}
	args := map[string]any{"threadId": thread, "attachments": atts}
	if KeyedAttachmentSend && requestID != "" {
		args["clientRequestId"] = requestID
	}
	if body != "" {
		args["message"] = body
	}
	err := c.CallTool(ctx, "t3_thread_send_attachments", args, &result)
	if err != nil {
		return Receipt{}, fmt.Errorf("message delivery unconfirmed: %w", err)
	}
	if result.MessageID == "" {
		return Receipt{}, errors.New("message delivery unconfirmed: no message id")
	}
	return result, nil
}

// ReadMessageIDs follows T3's exclusive earlierPosition cursor. Recovery
// needs the message metadata only, so request the smallest text excerpt.
func (c *Client) ReadMessageIDs(ctx context.Context, thread string, before *int) (Page, error) {
	return c.read(ctx, thread, before, true)
}

func (c *Client) read(ctx context.Context, thread string, before *int, metadataOnly bool) (Page, error) {
	var page Page
	maxChars := 16384
	if metadataOnly {
		maxChars = 1
		// T3 explicitly returns null at the start of history. A missing
		// cursor is an incomplete read and cannot authorise another send.
		missing := -1
		page.EarlierPosition = &missing
	}
	args := map[string]any{"threadId": thread, "view": "messages", "limit": 100, "maxCharsPerItem": maxChars, "runLimit": 1}
	if before != nil {
		args["beforePosition"] = *before
	}
	err := c.CallTool(ctx, "t3_thread_read", args, &page)
	if err != nil || page.Thread.ThreadID != thread {
		return Page{}, errors.New("cannot read the configured conversation")
	}
	sort.SliceStable(page.Items, func(i, j int) bool { return page.Items[i].Position < page.Items[j].Position })
	if metadataOnly && (page.Items == nil || before != nil && (len(page.Items) == 0 || page.Items[len(page.Items)-1].Position >= *before)) {
		return Page{}, errors.New("incomplete conversation history")
	}
	if p := page.EarlierPosition; metadataOnly && p != nil && (*p < 0 || len(page.Items) == 0 || *p != page.Items[0].Position) {
		return Page{}, errors.New("invalid conversation history cursor")
	}
	return page, nil
}

// OwnerInputPending protects an interaction in progress from a steering
// restart. T3 counts runtime questions and approvals on the thread. Other
// cards (including secrets) are waiting activity items, updated in place.
// Read only metadata and follow older pages while still in the active run.
func (c *Client) OwnerInputPending(ctx context.Context, thread string) (bool, error) {
	args := map[string]any{"threadId": thread, "view": "activity", "limit": 100, "maxCharsPerItem": 1, "runLimit": 1}
	var before *int
	for {
		var page struct {
			Thread struct {
				ThreadID, ActiveRunID string
				PendingRequestCount   int
			}
			Items           []Item
			EarlierPosition *int
		}
		if err := c.CallTool(ctx, "t3_thread_read", args, &page); err != nil || page.Thread.ThreadID != thread || page.Items == nil {
			return false, errors.New("cannot check for pending owner input")
		}
		if page.Thread.PendingRequestCount > 0 {
			return true, nil
		}
		active := page.Thread.ActiveRunID
		olderRun := false
		for _, item := range page.Items {
			if item.SourceThreadID != "" && item.SourceThreadID != thread {
				continue
			}
			if strings.HasSuffix(item.Type, "_request") && (item.Status == "waiting" || item.Status == "pending") {
				return true, nil
			}
			if item.RunID != "" && item.RunID != active {
				olderRun = true
			}
		}
		next := page.EarlierPosition
		if active == "" || olderRun || next == nil {
			return false, nil
		}
		if *next < 0 || len(page.Items) == 0 || before != nil && *next >= *before {
			return false, errors.New("invalid activity cursor")
		}
		before = next
		args["beforePosition"] = *next
	}
}

func (c *Client) Send(ctx context.Context, thread, requestID, body string) (Receipt, error) {
	return c.SendChecked(ctx, thread, requestID, body, nil)
}

// ErrThreadUnavailable is returned before a mutating call can be made.
var ErrThreadUnavailable = errors.New("the conversation is no longer available")

// SendChecked checks a revocable authorization after reading pending input.
func (c *Client) SendChecked(ctx context.Context, thread, requestID, body string, allowed func() bool) (Receipt, error) {
	var result Receipt
	if thread == "" || requestID == "" || strings.TrimSpace(body) == "" {
		return result, errors.New("incomplete message")
	}
	mode := "auto"
	// If the check fails, queueing remains safe and still starts an idle thread.
	if pending, err := c.OwnerInputPending(ctx, thread); err != nil || pending {
		mode = "queue"
	}
	err := c.CallToolChecked(ctx, "t3_thread_send", map[string]any{"threadId": thread, "message": body, "mode": mode, "clientRequestId": requestID}, &result, allowed)
	if err != nil {
		return Receipt{}, fmt.Errorf("message delivery unconfirmed: %w", err)
	}
	if result.MessageID == "" {
		return Receipt{}, errors.New("message delivery unconfirmed: no message id")
	}
	return result, nil
}
