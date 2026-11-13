// Package room4meetingus is the reusable group room entry core of meetingus:
// entry intents, epochs and their gate, admissions, the device-slot
// credential ledger, the provider room claim, and the entry button state.
//
// Products bind through contract4meetingus (EntryAuthority, ScheduleSource)
// and a facade4meetingus.RecordFactory for the canonical Meeting. All room
// records live under client-denied paths (spaces/{s}/ext/meetingus/rooms/...,
// ext/meetingus/entryAttempts/... and ext/meetingus/roomLocators/...).
// Time is read only through the injected clock. See README.md for the
// decisions taken where the design documents were silent or in conflict.
package room4meetingus
