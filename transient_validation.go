// Copyright 2026 Proofpoint, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//     http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bahamut

import (
	"fmt"
	"log/slog"
	"net/http"

	"go.acuvity.ai/elemental"
)

// A TransientValidationEnforcement defines how a skipped transient validation is reported.
type TransientValidationEnforcement int

// Various values of TransientValidationEnforcement.
const (
	// TransientValidationEnforcementOff does not verify anything.
	TransientValidationEnforcementOff TransientValidationEnforcement = iota

	// TransientValidationEnforcementLog logs an error.
	TransientValidationEnforcementLog

	// TransientValidationEnforcementFail fails the request, after the processor ran.
	TransientValidationEnforcementFail
)

// String returns the name of the enforcement mode.
func (m TransientValidationEnforcement) String() string {

	switch m {
	case TransientValidationEnforcementOff:
		return "off"
	case TransientValidationEnforcementLog:
		return "log"
	case TransientValidationEnforcementFail:
		return "fail"
	default:
		return fmt.Sprintf("TransientValidationEnforcement(%d)", int(m))
	}
}

func checkTransientValidation(ctx *bcontext, mode TransientValidationEnforcement) error {

	if mode == TransientValidationEnforcementOff {
		return nil
	}

	if _, ok := ctx.inputData.(elemental.TransientValidator); !ok {
		return nil
	}

	if ctx.TransientValidationRecorded() || ctx.TransientValidationDelegated() {
		return nil
	}

	if mode == TransientValidationEnforcementLog {
		slog.Error("Transient validation skipped: the processor must call ValidateTransient with the context, or delegate it",
			"operation", ctx.request.Operation,
			"identity", ctx.request.Identity.Name,
			"namespace", ctx.request.Namespace,
			"objectID", ctx.request.ObjectID,
		)
		return nil
	}

	return elemental.NewError(
		"Internal Server Error",
		fmt.Sprintf("The transient attributes of %s have not been validated", ctx.request.Identity.Name),
		"bahamut",
		http.StatusInternalServerError,
	)
}
