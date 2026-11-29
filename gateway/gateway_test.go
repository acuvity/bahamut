package gateway

import (
	"crypto/tls"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opentracing/opentracing-go"
	. "github.com/smartystreets/goconvey/convey"
	"go.acuvity.ai/bahamut"
	"go.acuvity.ai/tg/tglib"
	"golang.org/x/time/rate"
)

type simpleUpstreamer struct {
	ups1    *httptest.Server
	ups2    *httptest.Server
	nextErr error
}

func (u *simpleUpstreamer) Upstream(req *http.Request) (upstream Upstream, err error) {

	if u.nextErr != nil {
		e := u.nextErr
		u.nextErr = nil
		return Upstream{}, e
	}
	switch req.URL.Path {
	case "/ups1":
		return Upstream{Address: strings.Replace(u.ups1.URL, "https://", "", 1)}, nil
	case "/ups2":
		return Upstream{Address: strings.Replace(u.ups2.URL, "https://", "", 1)}, nil
	default:
		return Upstream{}, nil
	}
}

// Implement LatencyBasedUpstreamer interface
func (u *simpleUpstreamer) CollectLatency(address string, rt time.Duration) {
	// noop
}

type simpleCORSController struct {
	allowed string
}

func (c *simpleCORSController) PolicyForRequest(r *http.Request) *bahamut.CORSPolicy {
	if r.Header.Get("Origin") != c.allowed {
		return &bahamut.CORSPolicy{}
	}
	return &bahamut.CORSPolicy{AllowOrigin: c.allowed}
}

type fakeMetricManager struct {
	registerWSConnectionCalled    atomic.Int64
	unregisterWSConnectionCalled  atomic.Int64
	registerTCPConnectionCalled   atomic.Int64
	unregisterTCPConnectionCalled atomic.Int64
}

func (m *fakeMetricManager) MeasureRequest(method string, path string) bahamut.FinishMeasurementFunc {
	return func(code int, span opentracing.Span) time.Duration { return 0 }
}

func (m *fakeMetricManager) MeasureGenericRequest(method string, path string) bahamut.FinishMeasurementFunc {
	return func(code int, span opentracing.Span) time.Duration { return 0 }
}

func (m *fakeMetricManager) RegisterWSConnection() {
	m.registerWSConnectionCalled.Add(1)
}
func (m *fakeMetricManager) UnregisterWSConnection() {
	m.unregisterWSConnectionCalled.Add(1)
}
func (m *fakeMetricManager) RegisterTCPConnection() {
	m.registerTCPConnectionCalled.Add(1)
}
func (m *fakeMetricManager) UnregisterTCPConnection() {
	m.unregisterTCPConnectionCalled.Add(1)
}
func (m *fakeMetricManager) Write(w http.ResponseWriter, r *http.Request) {}

func makeServerCert() tls.Certificate {
	certPem, keyPem, err := tglib.Issue(pkix.Name{}, tglib.OptIssueTypeServerAuth())
	if err != nil {
		panic(err)
	}

	cert, key, err := tglib.ReadCertificate(pem.EncodeToMemory(certPem), pem.EncodeToMemory(keyPem), "")
	if err != nil {
		panic(err)
	}

	tlsCert, err := tglib.ToTLSCertificate(cert, key)
	if err != nil {
		panic(err)
	}

	return tlsCert
}

type simpleLimiter struct{}

func (l *simpleLimiter) ExtractRates(r *http.Request) (rate.Limit, int, error) {
	return rate.Limit(100), 1000, nil
}

func (l *simpleLimiter) ExtractSource(req *http.Request) (token string, err error) {
	return "default", nil
}

func TestGateway(t *testing.T) {

	Convey("Given I have 2 tls upstreams and an Upstreamer", t, func() {

		ups1 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

			if r.Header.Get("inject") != "" {
				w.Header().Add("inject", r.Header.Get("inject"))
			}

			w.WriteHeader(601)
		}))
		defer ups1.Close()

		ups2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(602)
		}))
		defer ups2.Close()

		u := &simpleUpstreamer{
			ups1: ups1,
			ups2: ups2,
		}

		Convey("When I start the gateway with no front end TLS config", func() {

			mm := &fakeMetricManager{}

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionEnableProxyProtocol(true, "0.0.0.0/0"),
				OptionSourceRateLimitingDynamic(&simpleLimiter{}),
				OptionTCPGlobalRateLimiting(200.0, 200.0),
				OptionSourceMaxConnections(100),
				OptionUpstreamConfig(0, 0, 0, 0, 0, "NetworkErrorRatio() > 0.5", false),
				OptionEnableTrace(true),
				OptionMetricsManager(mm),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups1", nil)
				req.Close = true
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 601)
			})

			Convey("Then we I call existing ep2", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups2", nil)
				req.Close = true
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 602)
			})

			Convey("Then we I call existing ep3", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups3", nil)
				req.Close = true
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 503)
			})

			Convey("Then we I call and get a ErrUpstreamerTooManyRequests", func() {
				u.nextErr = ErrUpstreamerTooManyRequests
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups3", nil)
				req.Close = true
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, http.StatusTooManyRequests)
			})

			Convey("Then we I call and get an unknown error", func() {
				u.nextErr = fmt.Errorf("oh no")
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups3", nil)
				req.Close = true
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, http.StatusInternalServerError)
			})

			// Convey("Then the metric manager should have been called", func() {
			// 	So(atomic.AddInt64(&mm.registerTCPConnectionCalled, 0), ShouldBeGreaterThan, 0)
			// 	So(atomic.AddInt64(&mm.unregisterTCPConnectionCalled, 0), ShouldBeGreaterThan, 0)
			// })
		})

		Convey("When I start the gateway in maintenance", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionEnableProxyProtocol(true, "0.0.0.0/0"),
				OptionSourceRateLimitingDynamic(&simpleLimiter{}),
				OptionEnableMaintenance(true),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then calling a GET any api will return 423", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 423)
			})

			Convey("Then calling a OPTION any api will return 200", func() {
				req, _ := http.NewRequest(http.MethodOptions, "http://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 200)
			})
		})

		Convey("When I start the gateway with a custom request rewriter and response rewriter", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionEnableProxyProtocol(true, "0.0.0.0/0"),
				OptionSourceRateLimitingDynamic(&simpleLimiter{}),
				OptionSetCustomRequestRewriter(func(req *httputil.ProxyRequest, private bool) error {
					req.Out.Header.Add("inject", "hello")
					return nil
				}),
				OptionSetCustomResponseRewriter(func(req *http.Response) error {
					req.Header.Add("from-response", "hello")
					return nil
				}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 601)
				So(resp.Header.Get("inject"), ShouldEqual, "hello")
				So(resp.Header.Get("from-response"), ShouldEqual, "hello")
			})
		})

		Convey("When I start the gateway with a CORS access controller", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionAllowedCORSOrigin(bahamut.CORSOriginMirror),
				OptionCORSAccessControl(&simpleCORSController{allowed: "https://allowed"}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then calling a OPTION from an allowed origin will return the origin", func() {
				req, _ := http.NewRequest(http.MethodOptions, "http://127.0.0.1:7765/ups1", nil)
				req.Header.Set("Origin", "https://allowed")
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 200)
				So(resp.Header.Get("Access-Control-Allow-Origin"), ShouldEqual, "https://allowed")
				So(resp.Header.Get("Access-Control-Allow-Credentials"), ShouldBeEmpty)
			})

			Convey("Then calling a OPTION from another origin will return no origin", func() {
				req, _ := http.NewRequest(http.MethodOptions, "http://127.0.0.1:7765/ups1", nil)
				req.Header.Set("Origin", "https://other")
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 200)
				So(resp.Header.Get("Access-Control-Allow-Origin"), ShouldBeEmpty)
			})
		})

		Convey("When I start the gateway with a custom exact handler that handles the request", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionAdditionnalAllowedCORSOrigin([]string{"orig"}),
				OptionRegisterExactInterceptor("/hello", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					corsInjector()
					w.WriteHeader(604)
					return InterceptorActionStop, "", nil
				}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1 with origin", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/hello", nil)
				req.Header.Set("origin", "orig")
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 604)
				So(resp.Header.Get("Access-Control-Allow-Origin"), ShouldEqual, "orig")
				So(resp.Header.Get("Access-Control-Expose-Headers"), ShouldNotBeEmpty)
				So(resp.Header.Get("Access-Control-Allow-Credentials"), ShouldNotBeEmpty)
			})

			Convey("Then we I call existing ep 1 without origin", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/hello", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 604)
				So(resp.Header.Get("Access-Control-Allow-Origin"), ShouldBeEmpty)
				So(resp.Header.Get("Access-Control-Expose-Headers"), ShouldNotBeEmpty)
				So(resp.Header.Get("Access-Control-Allow-Credentials"), ShouldBeEmpty)
			})
		})

		Convey("When I start the gateway with a custom exact handler that modifies the request", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionMetricsManager(&fakeMetricManager{}),
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionRegisterExactInterceptor("/ups1", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					return InterceptorActionForwardWS, strings.Replace(u.ups2.URL, "https://", "", 1), nil
				}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 602)
			})
		})

		Convey("When I start the gateway with a custom suffix handler that handles the request", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionRegisterSuffixInterceptor("/hello", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					w.WriteHeader(604)
					return InterceptorActionStop, "", nil
				}),
			)

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			defer gw.Stop()

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/chien/hello", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 604)
			})
		})

		Convey("When I start the gateway with a custom suffix handler that modifies the request", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionMetricsManager(&fakeMetricManager{}),
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionRegisterSuffixInterceptor("/ups1", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					return InterceptorActionForwardDirect, strings.Replace(u.ups2.URL, "https://", "", 1), nil
				}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/chien/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 602)
			})
		})

		Convey("When I start the gateway with a custom prefix handler that returns an error", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionRegisterPrefixInterceptor("/ohnows", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					return InterceptorActionForward, "", fmt.Errorf("boom")
				}),
				OptionRegisterPrefixInterceptor("/ups1", func(w http.ResponseWriter, req *http.Request, ew ErrorWriter, corsInjector func()) (InterceptorAction, string, error) {
					return InterceptorActionForward, "", fmt.Errorf("boom")
				}),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:7765/ups1/chien", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 500)
			})
		})

		Convey("When I start the gateway with front end TLS config with proxyprotocol enabled", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionServerTLSConfig(&tls.Config{Certificates: []tls.Certificate{makeServerCert()}}),
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionTCPGlobalRateLimiting(200.0, 200.0),
				OptionSourceMaxConnections(100),
				OptionEnableProxyProtocol(true, "0.0.0.0/0"),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 601)
			})

			Convey("Then we I call existing ep2", func() {
				req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:7765/ups2", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 602)
			})
		})

		Convey("When I start the gateway with front end TLS config without proxyprotocol enabled", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionServerTLSConfig(&tls.Config{Certificates: []tls.Certificate{makeServerCert()}}),
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionTCPGlobalRateLimiting(200.0, 200.0),
				OptionSourceMaxConnections(100),
			)
			defer gw.Stop()

			So(err, ShouldBeNil)
			So(gw, ShouldNotBeNil)

			testclient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			}

			gw.Start()

			Convey("Then we I call existing ep 1", func() {
				req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:7765/ups1", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 601)
			})

			Convey("Then we I call existing ep2", func() {
				req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:7765/ups2", nil)
				resp, err := testclient.Do(req)
				So(err, ShouldBeNil)
				defer func() { _ = resp.Body.Close() }()
				So(resp.StatusCode, ShouldEqual, 602)
			})
		})

		Convey("When I start the gateway with front end TLS config with proxyprotocol enabled and a bad subnet", func() {

			gw, err := New(
				"127.0.0.1:7765",
				u,
				OptionServerTLSConfig(&tls.Config{Certificates: []tls.Certificate{makeServerCert()}}),
				OptionUpstreamTLSConfig(&tls.Config{InsecureSkipVerify: true}),
				OptionTCPGlobalRateLimiting(200.0, 200.0),
				OptionSourceMaxConnections(100),
				OptionEnableProxyProtocol(true, "oopsy"),
			)

			So(gw, ShouldBeNil)
			So(err, ShouldNotBeNil)
		})

	})
}
