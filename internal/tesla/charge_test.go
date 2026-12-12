package tesla

import (
	"errors"
	"testing"

	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"google.golang.org/protobuf/proto"
)

func TestEncodeChargeAction(t *testing.T) {
	for _, tc := range []struct {
		cmd string
		pct int
	}{{ChargeStop, 0}, {ChargeStart, 0}, {ChargeSetLimit, 80}} {
		raw, err := EncodeChargeAction(tc.cmd, tc.pct)
		if err != nil {
			t.Fatal(err)
		}
		var a carserver.Action
		if err := proto.Unmarshal(raw, &a); err != nil {
			t.Fatal(err)
		}
		va := a.GetVehicleAction()
		switch tc.cmd {
		case ChargeStop:
			if va.GetChargingStartStopAction().GetStop() == nil {
				t.Fatal("stop not encoded")
			}
		case ChargeStart:
			if va.GetChargingStartStopAction().GetStart() == nil {
				t.Fatal("start not encoded")
			}
		case ChargeSetLimit:
			if va.GetChargingSetLimitAction().GetPercent() != 80 {
				t.Fatal("limit not encoded")
			}
		}
	}
	if _, err := EncodeChargeAction(ChargeSetLimit, 10); err == nil {
		t.Fatal("limit below 50 must fail")
	}
	if _, err := EncodeChargeAction("honk", 0); err == nil {
		t.Fatal("unknown command must fail")
	}
}

func TestChargeNoop(t *testing.T) {
	if !chargeNoop(ChargeStop, errors.New("car rejected command: not_charging")) {
		t.Fatal("stopping a car that isn't charging is a no-op")
	}
	if !chargeNoop(ChargeStart, errors.New("car could not execute command: is_charging")) {
		t.Fatal("starting a charging car is a no-op")
	}
	if chargeNoop(ChargeStop, errors.New("vehicle unavailable")) {
		t.Fatal("real failures are not no-ops")
	}
}
