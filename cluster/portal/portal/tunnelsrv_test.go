/*
 * Copyright Octelium Labs, LLC. All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package portal

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"context"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	workspacecommon "github.com/octelium/cordium/cluster/common"
	"github.com/octelium/cordium/cluster/common/octeliumc"
	"github.com/octelium/cordium/cluster/common/suputils"
	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/cordium/cluster/portal/portal/acache"
	"github.com/octelium/cordium/cluster/portal/portal/middlewares"
	"github.com/octelium/cordium/pkg/apiutils/ucordiumv1"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/admin"
	"github.com/octelium/octelium/cluster/common/tests/tstuser"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
	"google.golang.org/grpc"
)

type testWorkspaceTunSrv struct {
	privK wgtypes.Key
	ccordiumv1.UnimplementedWorkspaceSupervisorServiceServer
	netTun  *netTun
	grpcSrv *grpc.Server
}

func (s *testWorkspaceTunSrv) ServeHTTP(w http.ResponseWriter, r *http.Request) {

}

func (s *testWorkspaceTunSrv) close() {
	if s.grpcSrv != nil {
		s.grpcSrv.Stop()
	}
}

func newTestWorkspaceTunSrv(t *testing.T, octeliumC octeliumc.ClientInterface) *testWorkspaceTunSrv {
	ret := &testWorkspaceTunSrv{}

	k, err := wgtypes.GeneratePrivateKey()
	assert.Nil(t, err)
	ret.privK = k

	_, addr, _ := net.ParseCIDR("10.100.100.1/32")

	ret.netTun, err = createNetstackTUN(addr)
	assert.Nil(t, err)

	logger := device.NewLogger(
		device.LogLevelSilent,
		"",
	)

	keySecret, err := octeliumC.CordiumC().GetSecret(context.Background(), &rmetav1.GetOptions{
		Name: "sys:ws-tunnel-wgkey",
	})
	assert.Nil(t, err)

	privKey, err := wgtypes.ParseKey(ucordiumv1.ToSecret(keySecret).GetValueStr())
	assert.Nil(t, err)

	pubK := privKey.PublicKey()

	cfg := func() string {

		var output strings.Builder
		output.WriteString(fmt.Sprintf("private_key=%s\n", wgKeyB64ToHex(ret.privK.String())))
		output.WriteString(fmt.Sprintf("listen_port=%d\n", workspacecommon.GetWorkspaceTunnelPort()))
		output.WriteString("replace_peers=true\n")

		output.WriteString(fmt.Sprintf("public_key=%s\n", wgKeyB64ToHex(pubK.String())))

		output.WriteString("replace_allowed_ips=true\n")

		output.WriteString(fmt.Sprintf("allowed_ip=%s\n", "10.100.100.2/32"))

		return output.String()
	}()

	device := device.NewDevice(ret.netTun, conn.NewDefaultBind(), logger)
	err = device.Up()
	assert.Nil(t, err)

	err = device.IpcSet(cfg)
	assert.Nil(t, err, "%+v", err)

	return ret
}

func (s *testWorkspaceTunSrv) GetTunnelPublicKey(ctx context.Context, req *ccordiumv1.GetTunnelPublicKeyRequest) (*ccordiumv1.GetTunnelPublicKeyResponse, error) {
	return &ccordiumv1.GetTunnelPublicKeyResponse{
		PublicKey: s.privK.PublicKey().String(),
	}, nil
}

func (s *testWorkspaceTunSrv) run() error {

	var lis net.Listener
	var err error

	if err := func() error {
		for i := 0; i < 100; i++ {
			lis, err = net.Listen("tcp", fmt.Sprintf(":%d", suputils.GetWorkspaceSupPort()))
			if err == nil {
				return nil
			}
			time.Sleep(1 * time.Second)
		}
		return err
	}(); err != nil {
		return err
	}

	s.grpcSrv = grpc.NewServer()

	go func() {

		ccordiumv1.RegisterWorkspaceSupervisorServiceServer(s.grpcSrv, s)
		if err := s.grpcSrv.Serve(lis); err != nil {
			return
		}
	}()

	go func() {
		listener, err := s.netTun.GetNetstackNet().ListenTCP(&net.TCPAddr{Port: 3000})
		if err != nil {
			panic(err)
		}
		http.HandleFunc("/", func(writer http.ResponseWriter, request *http.Request) {

			writer.WriteHeader(http.StatusOK)
		})
		http.Serve(listener, nil)

	}()

	return nil
}

func TestParseWorkspaceAppDomain(t *testing.T) {

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	invalids := []string{
		"",
		utilrand.GetRandomStringCanonical(3),
		utilrand.GetRandomStringCanonical(30),
		utilrand.GetRandomStringCanonical(300),
		"port_3000",
		"port_3000_workspace",
		"port_0_workspace.svc",
		"port_70000_workspace.svc",
		"port_num_workspace1.ws",
	}

	for _, invalid := range invalids {
		_, err := parseWorkspaceAppDomain(invalid)
		assert.NotNil(t, err)
	}

	type arg struct {
		str string
		res regexResult
	}
	valids := []arg{
		{
			str: "port_3000_workspace1.ws",
			res: regexResult{
				workspace: "workspace1",
				port:      3000,
				svc:       "ws",
				ns:        "default",
			},
		},

		{
			str: "port_43210_ws2.wssvc_ns1",
			res: regexResult{
				workspace: "ws2",
				port:      43210,
				svc:       "wssvc",
				ns:        "ns1",
			},
		},

		{
			str: "app1_workspace1.ws",
			res: regexResult{
				workspace:   "workspace1",
				application: "app1",
				svc:         "ws",
				ns:          "default",
			},
		},

		{
			str: "workspace1.ws",
			res: regexResult{
				workspace: "workspace1",
				svc:       "ws",
				ns:        "default",
			},
		},
	}

	for _, valid := range valids {
		res, err := parseWorkspaceAppDomain(valid.str)
		assert.Nil(t, err)
		assert.True(t, reflect.DeepEqual(res, &valid.res))
	}
}

func TestTunnelServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	acache, err := acache.NewCache()
	assert.Nil(t, err)

	tstTunSrv := newTestWorkspaceTunSrv(t, fakeC.OcteliumC)
	err = tstTunSrv.run()
	assert.Nil(t, err, "%+v", err)
	defer tstTunSrv.close()

	activityCtly, err := wsutils.NewActivityCtl(fakeC.OcteliumC)
	assert.Nil(t, err)

	region, err := fakeC.OcteliumC.CoreC().GetRegion(ctx, &rmetav1.GetOptions{Name: "default"})
	assert.Nil(t, err)

	tunSrv, err := newTunnelSrv(ctx, fakeC.OcteliumC, acache, "example.com", activityCtly, umetav1.GetObjectReference(region))
	assert.Nil(t, err)

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	ws := &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: utilrand.GetRandomStringCanonical(8),
			Uid:  uuid.New().String(),
		},
		Spec: &cordiumv1.Workspace_Spec{},
		Status: &cordiumv1.Workspace_Status{
			UserRef:    umetav1.GetObjectReference(usr.Usr),
			SessionRef: umetav1.GetObjectReference(usr.Session),
			State:      cordiumv1.Workspace_Status_RUNNING,
			RegionRef:  umetav1.GetObjectReference(region),
		},
	}

	ws, err = fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, ws)
	assert.Nil(t, err)

	err = acache.SetWorkspace(ws)
	assert.Nil(t, err)

	reqHTTP := httptest.NewRequest("POST", "http://localhost/auth/v1/token", nil)
	reqHTTP.Header.Set("X-Forwarded-Host", fmt.Sprintf("port_3000_%s.%s.example.com", ws.Metadata.Name, "svc"))
	reqCtx := &middlewares.RequestContext{
		Session: usr.Session,
	}

	reqHTTP = reqHTTP.WithContext(context.WithValue(ctx, middlewares.CtxRequestContext, reqCtx))
	w := httptest.NewRecorder()
	tunSrv.ServeHTTP(w, reqHTTP)
	resp := w.Result()
	assert.Equal(t, resp.StatusCode, http.StatusOK)

	t.Run("the tunCtx and its proxies are reused", func(t *testing.T) {
		tunCtx, err := tunSrv.getOrInitTunCtx(ctx, ws)
		assert.Nil(t, err)

		proxy, err := tunSrv.getProxy(tunCtx, 3000)
		assert.Nil(t, err)

		proxyAgain, err := tunSrv.getProxy(tunCtx, 3000)
		assert.Nil(t, err)
		assert.Same(t, proxy, proxyAgain)

		proxyOther, err := tunSrv.getProxy(tunCtx, 3001)
		assert.Nil(t, err)
		assert.NotSame(t, proxy, proxyOther)

		tunCtxAgain, err := tunSrv.getOrInitTunCtx(ctx, ws)
		assert.Nil(t, err)
		assert.Same(t, tunCtx, tunCtxAgain)
	})

	t.Run("a shared Application is reachable by another User", func(t *testing.T) {
		usrOther, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv,
			nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		appName := utilrand.GetRandomStringCanonical(6)

		wsShared := &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: utilrand.GetRandomStringCanonical(8),
				Uid:  uuid.New().String(),
			},
			Spec: &cordiumv1.Workspace_Spec{
				Applications: []*cordiumv1.Workspace_Spec_Application{
					{
						Name: appName,
						Port: 3000,
					},
				},
			},
			Status: &cordiumv1.Workspace_Status{
				UserRef:    umetav1.GetObjectReference(usr.Usr),
				SessionRef: umetav1.GetObjectReference(usr.Session),
				State:      cordiumv1.Workspace_Status_RUNNING,
				RegionRef:  umetav1.GetObjectReference(region),
				SharedPorts: []*cordiumv1.Workspace_Status_SharedPort{
					{
						ApplicationName: appName,
						Mode:            cordiumv1.Workspace_Status_SharedPort_ALL,
					},
				},
			},
		}

		wsShared, err = fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, wsShared)
		assert.Nil(t, err)

		err = acache.SetWorkspace(wsShared)
		assert.Nil(t, err)

		doReq := func(sess *corev1.Session, host string) int {
			req := httptest.NewRequest("GET", "http://localhost/", nil)
			req.Header.Set("X-Forwarded-Host", host)
			req = req.WithContext(context.WithValue(ctx, middlewares.CtxRequestContext,
				&middlewares.RequestContext{
					Session: sess,
				}))

			w := httptest.NewRecorder()
			tunSrv.ServeHTTP(w, req)
			return w.Result().StatusCode
		}

		assert.Equal(t, http.StatusOK, doReq(usrOther.Session,
			fmt.Sprintf("%s_%s.%s.example.com", appName, wsShared.Metadata.Name, "svc")))

		assert.Equal(t, http.StatusUnauthorized, doReq(usrOther.Session,
			fmt.Sprintf("port_3000_%s.%s.example.com", wsShared.Metadata.Name, "svc")))

		defaultHost := fmt.Sprintf("%s.%s.example.com", wsShared.Metadata.Name, "svc")
		assert.Equal(t, http.StatusUnauthorized, doReq(usrOther.Session, defaultHost))

		wsShared.Spec.Applications[0].IsDefault = true
		err = acache.SetWorkspace(wsShared)
		assert.Nil(t, err)
		assert.Equal(t, http.StatusOK, doReq(usrOther.Session, defaultHost))

		wsShared.Status.SpaceRef = &metav1.ObjectReference{
			Name: utilrand.GetRandomStringCanonical(8),
			Uid:  uuid.New().String(),
		}
		wsShared.Status.SharedPorts[0].Mode = cordiumv1.Workspace_Status_SharedPort_MEMBERS
		err = acache.SetWorkspace(wsShared)
		assert.Nil(t, err)
		assert.Equal(t, http.StatusUnauthorized, doReq(usrOther.Session, defaultHost))

		membership := &cordiumv1.Membership{
			Metadata: &metav1.Metadata{
				Name: workspacecommon.GetMembershipName(
					wsShared.Status.SpaceRef, umetav1.GetObjectReference(usrOther.Usr)),
			},
			Spec: &cordiumv1.Membership_Spec{},
			Status: &cordiumv1.Membership_Status{
				SpaceRef: wsShared.Status.SpaceRef,
				UserRef:  umetav1.GetObjectReference(usrOther.Usr),
			},
		}
		err = acache.SetMembership(membership)
		assert.Nil(t, err)
		assert.Equal(t, http.StatusOK, doReq(usrOther.Session, defaultHost))
		assert.Equal(t, http.StatusOK, doReq(usrOther.Session,
			fmt.Sprintf("%s_%s.%s.example.com", appName, wsShared.Metadata.Name, "svc")))
		assert.Equal(t, http.StatusUnauthorized, doReq(usrOther.Session,
			fmt.Sprintf("port_3000_%s.%s.example.com", wsShared.Metadata.Name, "svc")))

		err = acache.DeleteMembership(membership)
		assert.Nil(t, err)
		assert.Equal(t, http.StatusUnauthorized, doReq(usrOther.Session, defaultHost))
	})

	time.Sleep(2 * time.Second)
}

func TestTunnelInit(t *testing.T) {
	ctx := context.Background()

	tunSrv, err := newTunnelSrv(ctx, nil, nil, "example.com", nil, nil)
	assert.Nil(t, err)

	var isBlocked atomic.Bool
	blockedCh := make(chan struct{}, 1)
	tunSrv.initTunCtxFn = func(ctx context.Context, ws *cordiumv1.Workspace) (*tunCtx, error) {
		if isBlocked.CompareAndSwap(true, false) {
			blockedCh <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &tunCtx{wsUID: ws.Metadata.Uid}, nil
	}

	newWorkspace := func(t *testing.T) *cordiumv1.Workspace {
		ret := &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: utilrand.GetRandomStringCanonical(8),
				Uid:  uuid.New().String(),
			},
			Status: &cordiumv1.Workspace_Status{},
		}
		t.Cleanup(func() {
			assert.Nil(t, tunSrv.remove(ret))
		})
		return ret
	}

	getLen := func() int {
		tunSrv.tunMap.mu.RLock()
		defer tunSrv.tunMap.mu.RUnlock()
		return len(tunSrv.tunMap.tunMap)
	}

	type result struct {
		tunCtx *tunCtx
		err    error
	}

	startInit := func(ctx context.Context, ws *cordiumv1.Workspace) chan *result {
		ret := make(chan *result, 1)
		go func() {
			tunCtx, err := tunSrv.getOrInitTunCtx(ctx, ws)
			ret <- &result{tunCtx: tunCtx, err: err}
		}()
		return ret
	}

	t.Run("an unreachable Workspace does not block the others", func(t *testing.T) {
		wsReady := newWorkspace(t)
		readyTunCtx, err := tunSrv.getOrInitTunCtx(ctx, wsReady)
		assert.Nil(t, err)

		startedAt := time.Now()
		ws := newWorkspace(t)
		isBlocked.Store(true)
		firstCh := startInit(ctx, ws)
		<-blockedCh
		secondCh := startInit(ctx, ws)

		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		tunCtx, err := tunSrv.getOrInitTunCtx(cctx, wsReady)
		assert.Nil(t, err)
		assert.Same(t, readyTunCtx, tunCtx)

		_, err = tunSrv.getOrInitTunCtx(cctx, newWorkspace(t))
		assert.Nil(t, err)

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		_, err = tunSrv.getOrInitTunCtx(canceledCtx, ws)
		assert.ErrorIs(t, err, context.Canceled)

		assert.Less(t, time.Since(startedAt), tunInitTimeout)
		assert.Equal(t, 0, len(firstCh))
		assert.Equal(t, 0, len(secondCh))

		for _, ch := range []chan *result{firstCh, secondCh} {
			select {
			case res := <-ch:
				assert.NotNil(t, res.err)
				assert.Nil(t, res.tunCtx)
			case <-time.After(2 * tunInitTimeout):
				t.Fatal("The tunnel initialization did not time out")
			}
		}
		assert.Equal(t, 2, getLen())

		_, err = tunSrv.getOrInitTunCtx(ctx, ws)
		assert.Nil(t, err)
	})

	t.Run("concurrent requests share the same tunnel", func(t *testing.T) {
		ws := newWorkspace(t)
		var chs []chan *result
		for range 20 {
			chs = append(chs, startInit(ctx, ws))
		}
		first := <-chs[0]
		assert.Nil(t, first.err)
		for _, ch := range chs[1:] {
			assert.Same(t, first.tunCtx, (<-ch).tunCtx)
		}
	})

	t.Run("a Workspace that stops during the initialization", func(t *testing.T) {
		ws := newWorkspace(t)
		isBlocked.Store(true)
		ch := startInit(ctx, ws)
		<-blockedCh

		assert.Nil(t, tunSrv.remove(ws))
		select {
		case res := <-ch:
			assert.NotNil(t, res.err)
		case <-time.After(tunInitTimeout / 2):
			t.Fatal("The tunnel initialization was not canceled")
		}
		assert.Equal(t, 0, getLen())
	})

	t.Run("a restarted Workspace gets a new tunnel", func(t *testing.T) {
		ws := newWorkspace(t)
		tunCtx, err := tunSrv.getOrInitTunCtx(ctx, ws)
		assert.Nil(t, err)

		assert.Nil(t, tunSrv.remove(ws))
		assert.True(t, tunCtx.isClosed)
		assert.Equal(t, 0, getLen())

		newCtx, err := tunSrv.getOrInitTunCtx(ctx, ws)
		assert.Nil(t, err)
		assert.NotSame(t, tunCtx, newCtx)
	})
}

func newTestTunnelProxy(t *testing.T, upstream *httptest.Server) *httputil.ReverseProxy {
	_, addr, err := net.ParseCIDR("10.100.100.2/32")
	assert.Nil(t, err)

	tundev, err := createNetstackTUN(addr)
	assert.Nil(t, err)
	t.Cleanup(func() {
		tundev.Close()
	})

	proxy := (&tunnelSrv{}).newProxy(&tunCtx{tundev: tundev}, 8080).(*httputil.ReverseProxy)
	proxy.Transport = &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		},
	}

	return proxy
}

func TestTunnelProxyScrubRequest(t *testing.T) {
	var hdr http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
	}))
	defer upstream.Close()

	proxy := newTestTunnelProxy(t, upstream)

	doReq := func(reqHdr http.Header) http.Header {
		req := httptest.NewRequest("GET", "http://localhost/", nil)
		req.Header = reqHdr
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		return hdr
	}

	{
		res := doReq(http.Header{
			"Cookie":                 []string{"octelium_auth=access; app=1; octelium_rt=refresh", "Octelium_login_state=1", "other=a=b"},
			"X-Octelium-Session-Uid": []string{"uid"},
			"X-Octelium-Session-Ref": []string{"ref"},
			"X-Octelium-Req-Path":    []string{"/"},
			"Authorization":          []string{"Bearer app-token"},
			"X-App":                  []string{"app"},
		})

		assert.Equal(t, []string{"app=1", "other=a=b"}, res["Cookie"])
		assert.Equal(t, "Bearer app-token", res.Get("Authorization"))
		assert.Equal(t, "app", res.Get("X-App"))
		for name := range res {
			assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-octelium-"), name)
		}
	}

	{
		res := doReq(http.Header{
			"X-Octelium-Auth":          []string{"access"},
			"X-Octelium-Refresh-Token": []string{"refresh"},
			"Authorization":            []string{"Bearer app-token"},
		})

		assert.Empty(t, res.Get("X-Octelium-Auth"))
		assert.Empty(t, res.Get("X-Octelium-Refresh-Token"))
		assert.Equal(t, "Bearer app-token", res.Get("Authorization"))
	}

	{
		res := doReq(http.Header{
			"Cookie":        []string{"octelium_auth=; octelium_rt=refresh"},
			"Authorization": []string{"Bearer access"},
		})

		assert.NotContains(t, res, "Cookie")
		assert.NotContains(t, res, "Authorization")
	}

	{
		res := doReq(http.Header{
			"Authorization": []string{"Basic YXBwOmFwcA=="},
		})
		assert.Equal(t, "Basic YXBwOmFwcA==", res.Get("Authorization"))
	}
}

func TestTunnelProxyScrubResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, val := range []string{
			"octelium_auth=forged; Domain=example.com; Path=/",
			"app=1; Path=/",
			"Octelium_rt=forged; Domain=example.com",
			" =octelium_auth=forged; Domain=example.com",
			"other=octelium_auth",
		} {
			w.Header().Add("Set-Cookie", val)
		}
	}))
	defer upstream.Close()

	w := httptest.NewRecorder()
	newTestTunnelProxy(t, upstream).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/", nil))
	assert.Equal(t, []string{"app=1; Path=/", "other=octelium_auth"}, w.Result().Header["Set-Cookie"])
}

func TestTunnelProxyScrubUpgrade(t *testing.T) {
	hdrCh := make(chan http.Header, 1)
	upgrader := &websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdrCh <- r.Header.Clone()

		conn, err := upgrader.Upgrade(w, r, http.Header{
			"Set-Cookie": []string{"octelium_auth=forged; Domain=example.com", "app=1"},
		})
		if err != nil {
			return
		}
		defer conn.Close()

		typ, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		conn.WriteMessage(typ, msg)
	}))
	defer upstream.Close()

	portal := httptest.NewServer(newTestTunnelProxy(t, upstream))
	defer portal.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(strings.Replace(portal.URL, "http://", "ws://", 1), http.Header{
		"Cookie":                 []string{"octelium_auth=access; app=1"},
		"X-Octelium-Session-Uid": []string{"uid"},
	})
	assert.Nil(t, err, "%+v", err)
	defer conn.Close()

	hdr := <-hdrCh
	assert.Equal(t, []string{"app=1"}, hdr["Cookie"])
	assert.Empty(t, hdr.Get("X-Octelium-Session-Uid"))
	assert.Equal(t, []string{"app=1"}, resp.Header["Set-Cookie"])

	err = conn.WriteMessage(websocket.TextMessage, []byte("hello"))
	assert.Nil(t, err)
	_, msg, err := conn.ReadMessage()
	assert.Nil(t, err)
	assert.Equal(t, "hello", string(msg))
}
