package fetcher

import (
	"errors"
	"net/netip"
	"net/url"
	"testing"
)

func TestWave41DefensivePolicy(t *testing.T) {
	// Public routable control IP (IANA example.com) plus reserved documentation blocks.
	publicControl := netip.AddrFrom4([4]byte{93, 184, 216, 34})
	documentationV4 := netip.AddrFrom4([4]byte{192, 0, 2, 0})
	documentationV6 := netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8})
	loopback := netip.IPv6Loopback()
	mapped := func(ip netip.Addr) netip.Addr {
		return netip.AddrFrom16(ip.As16())
	}
	expect := func(t *testing.T, category string, ip netip.Addr, blocked bool) {
		t.Helper()
		if IsBlockedIP(ip) != blocked {
			t.Errorf("%s: unexpected address decision", category)
		}
	}

	t.Run("allow_control", func(t *testing.T) {
		expect(t, "allow/public-control", publicControl, false)
	})
	t.Run("existing_denials", func(t *testing.T) {
		expect(t, "deny/loopback", loopback, true)
		expect(t, "deny/documentation-v4", documentationV4, true)
		expect(t, "deny/documentation-v6", documentationV6, true)
		expect(t, "deny/multicast", netip.AddrFrom16([16]byte{0xff, 0x02}), true)
	})
	t.Run("frozen_reservations", func(t *testing.T) {
		expect(t, "deny/this-network", netip.AddrFrom4([4]byte{0, 0, 0, 2}), true)
		expect(t, "deny/legacy-compatibility", netip.AddrFrom16([16]byte{15: 2}), true)
		expect(t, "deny/site-local", netip.AddrFrom16([16]byte{0xfe, 0xc0}), true)
	})
	t.Run("mapped_equivalence", func(t *testing.T) {
		v4Loopback := netip.AddrFrom4([4]byte{127, 0, 0, 1})
		expect(t, "equal/plain-allow", publicControl, false)
		expect(t, "equal/mapped-allow", mapped(publicControl), false)
		expect(t, "equal/plain-deny", v4Loopback, true)
		expect(t, "equal/mapped-deny", mapped(v4Loopback), true)
		expect(t, "equal/mapped-documentation-v4", mapped(documentationV4), true)
	})
	t.Run("invalid_unspecified", func(t *testing.T) {
		expect(t, "invalid/zero-value", netip.Addr{}, true)
		expect(t, "invalid/unspecified-v4", netip.IPv4Unspecified(), true)
		expect(t, "invalid/unspecified-v6", netip.IPv6Unspecified(), true)
	})
	t.Run("scope_metadata", func(t *testing.T) {
		expect(t, "scope/mapped-public", mapped(publicControl).WithZone("fixture"), true)
		expect(t, "scope/loopback-unchanged", loopback.WithZone("fixture"), true)
	})
	t.Run("target_shape_scope", func(t *testing.T) {
		// Opaque prevents this shape-only struct from serializing as a target URL.
		shape := &url.URL{Scheme: "https", Opaque: "shape-only", Host: "[" + loopback.WithZone("fixture").String() + "]"}
		if err := validateTarget(shape); !errors.Is(err, ErrUnsafeURL) {
			t.Error("scope/target-shape: expected unsafe URL error")
		}
	})
	t.Run("target_shape_control", func(t *testing.T) {
		shape := &url.URL{Scheme: "https", Opaque: "shape-only", Host: "example.invalid"}
		if validateTarget(shape) != nil {
			t.Error("allow/target-shape: unexpected rejection")
		}
	})
}
