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
	"context"
	"errors"
	"net/http"
	"testing"

	// nolint:revive // Allow dot imports for readability in tests
	. "github.com/smartystreets/goconvey/convey"
	"go.acuvity.ai/elemental"
	testmodel "go.acuvity.ai/elemental/test/model"
)

type transientList struct {
	*testmodel.List
}

func (o *transientList) ValidateTransient(r elemental.TransientValidationRecorder) error {
	if r != nil {
		r.RecordTransientValidation()
	}
	return nil
}

func (o *transientList) ValidateTransientValues() error { return nil }

type transientProcessor struct {
	process func(Context) error
}

func (p *transientProcessor) ProcessCreate(ctx Context) error { return p.process(ctx) }
func (p *transientProcessor) ProcessUpdate(ctx Context) error { return p.process(ctx) }

func validateTransientInput(ctx Context) error {
	return ctx.InputData().(elemental.TransientValidator).ValidateTransient(ctx)
}

func delegateTransientValidation(ctx Context) error {
	ctx.SetTransientValidationDelegated(true)
	return nil
}

func skipTransientValidation(Context) error { return nil }

func transientUnmarshaller(*elemental.Request) (elemental.Identifiable, error) {
	return &transientList{List: &testmodel.List{Name: "name"}}, nil
}

func TestTransientValidationEnforcement_String(t *testing.T) {

	Convey("Given the enforcement modes", t, func() {
		So(TransientValidationEnforcementOff.String(), ShouldEqual, "off")
		So(TransientValidationEnforcementLog.String(), ShouldEqual, "log")
		So(TransientValidationEnforcementFail.String(), ShouldEqual, "fail")
		So(TransientValidationEnforcement(42).String(), ShouldEqual, "TransientValidationEnforcement(42)")
	})
}

func TestContext_TransientValidation(t *testing.T) {

	Convey("Given a new context", t, func() {

		ctx := newContext(context.Background(), elemental.NewRequest())

		Convey("Then nothing should be recorded nor delegated", func() {
			So(ctx.TransientValidationRecorded(), ShouldBeFalse)
			So(ctx.TransientValidationDelegated(), ShouldBeFalse)
		})

		Convey("When I record the transient validation", func() {

			ctx.RecordTransientValidation()

			Convey("Then it should be recorded, but not delegated", func() {
				So(ctx.TransientValidationRecorded(), ShouldBeTrue)
				So(ctx.TransientValidationDelegated(), ShouldBeFalse)
			})

			Convey("Then a duplicate should keep it", func() {
				So(ctx.Duplicate().TransientValidationRecorded(), ShouldBeTrue)
			})
		})

		Convey("When I delegate the transient validation", func() {

			ctx.SetTransientValidationDelegated(true)

			Convey("Then it should be delegated, but not recorded", func() {
				So(ctx.TransientValidationDelegated(), ShouldBeTrue)
				So(ctx.TransientValidationRecorded(), ShouldBeFalse)
			})

			Convey("Then a duplicate should keep it", func() {
				So(ctx.Duplicate().TransientValidationDelegated(), ShouldBeTrue)
			})

			Convey("Then I should be able to undo it", func() {
				ctx.SetTransientValidationDelegated(false)
				So(ctx.TransientValidationDelegated(), ShouldBeFalse)
			})
		})

		Convey("Then it should be an elemental.TransientValidationRecorder", func() {
			var r elemental.TransientValidationRecorder = ctx
			So(r, ShouldNotBeNil)
		})
	})

	Convey("Given a nil context", t, func() {

		var ctx *bcontext

		Convey("Then using it as a recorder should not panic", func() {
			var r elemental.TransientValidationRecorder = ctx
			So(func() { r.RecordTransientValidation() }, ShouldNotPanic)
			So(func() { ctx.SetTransientValidationDelegated(true) }, ShouldNotPanic)
			So(ctx.TransientValidationRecorded(), ShouldBeFalse)
			So(ctx.TransientValidationDelegated(), ShouldBeFalse)
		})
	})
}

func TestMockContext_TransientValidation(t *testing.T) {

	Convey("Given a new mock context", t, func() {

		ctx := NewMockContext(context.Background())

		Convey("When I record and delegate the transient validation", func() {

			ctx.RecordTransientValidation()
			ctx.SetTransientValidationDelegated(true)

			Convey("Then it should be exposed", func() {
				So(ctx.MockTransientValidationRecorded, ShouldBeTrue)
				So(ctx.MockTransientValidationDelegated, ShouldBeTrue)
				So(ctx.TransientValidationRecorded(), ShouldBeTrue)
				So(ctx.TransientValidationDelegated(), ShouldBeTrue)
			})

			Convey("Then a duplicate should keep it", func() {
				d := ctx.Duplicate()
				So(d.TransientValidationRecorded(), ShouldBeTrue)
				So(d.TransientValidationDelegated(), ShouldBeTrue)
			})
		})
	})

	Convey("Given a nil mock context", t, func() {

		var ctx *MockContext

		Convey("Then using it should not panic", func() {
			So(func() { ctx.RecordTransientValidation() }, ShouldNotPanic)
			So(func() { ctx.SetTransientValidationDelegated(true) }, ShouldNotPanic)
			So(ctx.TransientValidationRecorded(), ShouldBeFalse)
			So(ctx.TransientValidationDelegated(), ShouldBeFalse)
		})
	})
}

func TestCheckTransientValidation(t *testing.T) {

	newCtx := func(input any) *bcontext {
		request := elemental.NewRequest()
		request.Identity = testmodel.ListIdentity
		ctx := newContext(context.Background(), request)
		ctx.inputData = input
		return ctx
	}

	Convey("Given an input that is an elemental.TransientValidator", t, func() {

		ctx := newCtx(&transientList{List: testmodel.NewList()})

		Convey("When the validation has neither been recorded nor delegated", func() {

			Convey("Then it should pass when the enforcement is off", func() {
				So(checkTransientValidation(ctx, TransientValidationEnforcementOff), ShouldBeNil)
			})

			Convey("Then it should pass when the enforcement only logs", func() {
				So(checkTransientValidation(ctx, TransientValidationEnforcementLog), ShouldBeNil)
			})

			Convey("Then it should fail with an internal error when the enforcement fails", func() {
				err := checkTransientValidation(ctx, TransientValidationEnforcementFail)
				So(err, ShouldNotBeNil)
				var eerr elemental.Error
				So(errors.As(err, &eerr), ShouldBeTrue)
				So(eerr.Code, ShouldEqual, http.StatusInternalServerError)
				So(eerr.Description, ShouldEqual, "The transient attributes of list have not been validated")
			})
		})

		Convey("When the validation has been recorded", func() {
			ctx.RecordTransientValidation()
			So(checkTransientValidation(ctx, TransientValidationEnforcementFail), ShouldBeNil)
		})

		Convey("When the validation has been delegated", func() {
			ctx.SetTransientValidationDelegated(true)
			So(checkTransientValidation(ctx, TransientValidationEnforcementFail), ShouldBeNil)
		})
	})

	Convey("Given an input that is not an elemental.TransientValidator", t, func() {
		So(checkTransientValidation(newCtx(testmodel.NewList()), TransientValidationEnforcementFail), ShouldBeNil)
		So(checkTransientValidation(newCtx(nil), TransientValidationEnforcementFail), ShouldBeNil)
	})
}

func TestDispatchers_transientValidationEnforcement(t *testing.T) {

	type dispatcher func(*bcontext, processorFinderFunc, Auditer, eventPusherFunc) error

	dispatchers := map[string]dispatcher{
		"create": func(ctx *bcontext, finder processorFinderFunc, auditer Auditer, pusher eventPusherFunc) error {
			return dispatchCreateOperation(
				ctx, finder, testmodel.Manager(), transientUnmarshaller, nil, nil, pusher, auditer, false, nil,
				TransientValidationEnforcementFail,
			)
		},
		"update": func(ctx *bcontext, finder processorFinderFunc, auditer Auditer, pusher eventPusherFunc) error {
			return dispatchUpdateOperation(
				ctx, finder, testmodel.Manager(), transientUnmarshaller, nil, nil, pusher, auditer, false, nil, nil, nil,
				TransientValidationEnforcementFail,
			)
		},
		"patch converted to an update": func(ctx *bcontext, finder processorFinderFunc, auditer Auditer, pusher eventPusherFunc) error {
			retriever := func(*elemental.Request) (elemental.Identifiable, error) {
				return &transientList{List: &testmodel.List{ID: "a", Name: "stored"}}, nil
			}
			ctx.request.Data = []byte(`{"name": "patched"}`)
			return dispatchPatchOperation(
				ctx, finder, testmodel.Manager(), nil, nil, nil, pusher, auditer, false, nil, retriever, nil,
				TransientValidationEnforcementFail,
			)
		},
	}

	for name, dispatch := range dispatchers {

		Convey("Given a "+name+" of an elemental.TransientValidator with the enforcement failing", t, func() {

			run := func(process func(Context) error) (*mockPusher, error) {

				request := elemental.NewRequest()
				request.Identity = testmodel.ListIdentity
				request.ObjectID = "a"
				ctx := newContext(context.Background(), request)

				finder := func(elemental.Identity) (Processor, error) {
					return &transientProcessor{
						process: func(ctx Context) error {
							ctx.SetOutputData(testmodel.NewList())
							return process(ctx)
						},
					}, nil
				}

				pusher := &mockPusher{}

				return pusher, dispatch(ctx, finder, &mockAuditer{}, pusher.Push)
			}

			Convey("When the processor validates the input with the context", func() {
				pusher, err := run(validateTransientInput)
				So(err, ShouldBeNil)
				So(len(pusher.events), ShouldEqual, 1)
			})

			Convey("When the processor delegates the validation", func() {
				pusher, err := run(delegateTransientValidation)
				So(err, ShouldBeNil)
				So(len(pusher.events), ShouldEqual, 1)
			})

			Convey("When the processor skips the validation", func() {
				pusher, err := run(skipTransientValidation)
				Convey("Then it should fail without pushing the event", func() {
					So(err, ShouldNotBeNil)
					So(err.Error(), ShouldContainSubstring, "The transient attributes of list have not been validated")
					So(len(pusher.events), ShouldEqual, 0)
				})
			})

			Convey("When the processor fails", func() {
				_, err := run(func(Context) error { return errors.New("boom") })
				Convey("Then the error of the processor should be returned", func() {
					So(err, ShouldNotBeNil)
					So(err.Error(), ShouldEqual, "boom")
				})
			})
		})
	}
}
