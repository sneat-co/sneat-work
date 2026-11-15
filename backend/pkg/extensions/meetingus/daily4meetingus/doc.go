// Package daily4meetingus implements provider4meetingus.Transport against the
// Daily REST API: rooms, entry tokens and presence, and
// provider4meetingus.LiveStreamer (RTMP live streaming, stream.go). It is a new implementation
// seeded from the frozen daily4commitius client; it imports nothing from it.
//
// No real account was available when this was written. Request and response
// shapes are PROVISIONAL (see testdata/README.md) until real captures replace
// the fixtures. All time comes from the injected clock; this package never reads
// the wall clock itself.
package daily4meetingus
