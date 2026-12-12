package tesla

import (
	"context"
	"fmt"
	"strings"

	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"google.golang.org/protobuf/proto"
)

// Charge commands accepted by Client.Charge.
const (
	ChargeStop     = "charge_stop"
	ChargeStart    = "charge_start"
	ChargeSetLimit = "set_charge_limit"
)

// ValidChargeCommand reports whether cmd (with limit pct for
// set_charge_limit) is a command Client.Charge accepts.
func ValidChargeCommand(cmd string, pct int) error {
	switch cmd {
	case ChargeStop, ChargeStart:
		return nil
	case ChargeSetLimit:
		if pct < 50 || pct > 100 {
			return fmt.Errorf("charge limit must be 50-100%%")
		}
		return nil
	}
	return fmt.Errorf("unknown charge command %q", cmd)
}

// EncodeChargeAction builds the signed carserver.Action for a charge command.
func EncodeChargeAction(cmd string, pct int) ([]byte, error) {
	if err := ValidChargeCommand(cmd, pct); err != nil {
		return nil, err
	}
	va := &carserver.VehicleAction{}
	switch cmd {
	case ChargeStop:
		va.VehicleActionMsg = &carserver.VehicleAction_ChargingStartStopAction{ChargingStartStopAction: &carserver.ChargingStartStopAction{
			ChargingAction: &carserver.ChargingStartStopAction_Stop{Stop: &carserver.Void{}},
		}}
	case ChargeStart:
		va.VehicleActionMsg = &carserver.VehicleAction_ChargingStartStopAction{ChargingStartStopAction: &carserver.ChargingStartStopAction{
			ChargingAction: &carserver.ChargingStartStopAction_Start{Start: &carserver.Void{}},
		}}
	case ChargeSetLimit:
		va.VehicleActionMsg = &carserver.VehicleAction_ChargingSetLimitAction{ChargingSetLimitAction: &carserver.ChargingSetLimitAction{
			Percent: int32(pct),
		}}
	}
	return proto.Marshal(&carserver.Action{ActionMsg: &carserver.Action_VehicleAction{VehicleAction: va}})
}

// chargeNoop reports whether the car's refusal means the requested state
// already holds (stopping a car that isn't charging, and the like). A
// sequence treats those as success.
func chargeNoop(cmd string, err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	switch cmd {
	case ChargeStop:
		return strings.Contains(msg, "not_charging") || strings.Contains(msg, "not charging")
	case ChargeStart:
		return strings.Contains(msg, "is_charging") || strings.Contains(msg, "already") || strings.Contains(msg, "complete")
	case ChargeSetLimit:
		return strings.Contains(msg, "already_set") || strings.Contains(msg, "already set")
	}
	return false
}

// Charge sends a charge command (charge_stop, charge_start or
// set_charge_limit with pct). The car must be awake. Refusals that mean the
// state already holds return nil. The transport follows the navigation
// setting: REST, or a signed infotainment command.
func (c *Client) Charge(ctx context.Context, cmd string, pct int) error {
	if err := ValidChargeCommand(cmd, pct); err != nil {
		return err
	}
	var err error
	if c.Config.NavTransport == TransportREST {
		var body map[string]any
		if cmd == ChargeSetLimit {
			body = map[string]any{"percent": pct}
		}
		err = c.restCommand(ctx, cmd, body)
	} else {
		var payload []byte
		if payload, err = EncodeChargeAction(cmd, pct); err != nil {
			return err
		}
		params := map[string]any{}
		if cmd == ChargeSetLimit {
			params["percent"] = pct
		}
		err = c.withInfotainment(ctx, func(send sendFunc) error {
			return send(cmd, params, payload)
		})
	}
	if chargeNoop(cmd, err) {
		return nil
	}
	return err
}
