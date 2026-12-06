package app

import (
	"context"
	"errors"

	"github.com/pion/webrtc/v4"
)

// WarmWebRTCNetwork opens and closes a short-lived ICE transport. The Windows
// desktop app uses it during startup so Windows Firewall can ask for network
// access before the user starts a screen session.
func (s *Service) WarmWebRTCNetwork(ctx context.Context) error {
	peer, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer peer.Close()

	if _, err := peer.CreateDataChannel("mirrhub-network-check", nil); err != nil {
		return err
	}
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return errors.Join(errors.New("WebRTC network preflight timed out"), ctx.Err())
	case <-gathered:
		return nil
	}
}
