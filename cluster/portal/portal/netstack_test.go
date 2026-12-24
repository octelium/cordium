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
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

type testNetstackPeer struct {
	tun      *netTun
	device   *device.Device
	key      wgtypes.Key
	endpoint string
}

func newTestNetstackPeer(t *testing.T, address string) *testNetstackPeer {
	t.Helper()

	_, addr, err := net.ParseCIDR(address)
	require.Nil(t, err)
	tundev, err := createNetstackTUN(addr)
	require.Nil(t, err)
	key, err := wgtypes.GeneratePrivateKey()
	require.Nil(t, err)
	dev := device.NewDevice(tundev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, ""))
	t.Cleanup(dev.Close)
	require.Nil(t, dev.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=0\n", wgKeyB64ToHex(key.String()))))
	require.Nil(t, dev.Up())
	info, err := dev.IpcGet()
	require.Nil(t, err)
	var port string
	for _, line := range strings.Split(info, "\n") {
		if value, ok := strings.CutPrefix(line, "listen_port="); ok {
			port = value
			break
		}
	}
	require.NotEmpty(t, port)
	require.NotEqual(t, "0", port)

	return &testNetstackPeer{
		tun:      tundev,
		device:   dev,
		key:      key,
		endpoint: net.JoinHostPort("127.0.0.1", port),
	}
}

func TestNetstackWireGuard(t *testing.T) {
	portal := newTestNetstackPeer(t, "10.100.100.2/32")
	workspace := newTestNetstackPeer(t, "10.100.100.1/32")
	require.Nil(t, workspace.device.IpcSet(fmt.Sprintf(
		"replace_peers=true\npublic_key=%s\nreplace_allowed_ips=true\nallowed_ip=10.100.100.2/32\n",
		wgKeyB64ToHex(portal.key.PublicKey().String()),
	)))
	require.Nil(t, portal.device.IpcSet(toUAPI(portal.key, workspace.key.PublicKey(), nil, workspace.endpoint)))

	t.Run("TCP", func(t *testing.T) {
		listener, err := workspace.tun.GetNetstackNet().ListenTCP(&net.TCPAddr{
			IP:   net.ParseIP("10.100.100.1"),
			Port: 3000,
		})
		require.Nil(t, err)
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if !assert.Nil(t, err) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, err = w.Write(body)
			assert.Nil(t, err)
		})}
		served := make(chan error, 1)
		go func() { served <- server.Serve(listener) }()
		t.Cleanup(func() {
			assert.Nil(t, server.Close())
			assert.ErrorIs(t, <-served, http.ErrServerClosed)
		})
		transport := &http.Transport{
			DialContext:       portal.tun.GetNetstackNet().DialContext,
			DisableKeepAlives: true,
		}
		t.Cleanup(transport.CloseIdleConnections)
		client := &http.Client{Transport: transport}
		payload := bytes.Repeat([]byte("portal-wireguard-netstack"), 256)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "POST", "http://10.100.100.1:3000/", bytes.NewReader(payload))
		require.Nil(t, err)
		resp, err := client.Do(req)
		require.Nil(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.Nil(t, err)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, payload, body)
	})

	t.Run("UDP", func(t *testing.T) {
		address := &net.UDPAddr{IP: net.ParseIP("10.100.100.1"), Port: 3001}
		server, err := workspace.tun.GetNetstackNet().DialUDP(address, nil)
		require.Nil(t, err)
		t.Cleanup(func() { assert.Nil(t, server.Close()) })
		client, err := portal.tun.GetNetstackNet().DialUDP(nil, address)
		require.Nil(t, err)
		t.Cleanup(func() { assert.Nil(t, client.Close()) })
		require.Nil(t, server.SetDeadline(time.Now().Add(10*time.Second)))
		require.Nil(t, client.SetDeadline(time.Now().Add(10*time.Second)))

		_, err = client.Write([]byte("request"))
		require.Nil(t, err)
		buf := make([]byte, 128)
		n, peer, err := server.ReadFrom(buf)
		require.Nil(t, err)
		assert.Equal(t, "request", string(buf[:n]))
		_, err = server.WriteTo([]byte("response"), peer)
		require.Nil(t, err)
		n, err = client.Read(buf)
		require.Nil(t, err)
		assert.Equal(t, "response", string(buf[:n]))
	})
}

func TestNetstackCloseWithTraffic(t *testing.T) {
	_, addr, err := net.ParseCIDR("10.100.100.2/32")
	require.Nil(t, err)

	packetTun, err := createNetstackTUN(addr)
	require.Nil(t, err)
	packetConn, err := packetTun.GetNetstackNet().DialUDP(nil, &net.UDPAddr{
		IP:   net.ParseIP("10.100.100.1"),
		Port: 3001,
	})
	require.Nil(t, err)
	go packetConn.Write([]byte("packet"))
	packet := make([]byte, 1500)
	sizes := make([]int, 1)
	_, err = packetTun.Read([][]byte{packet}, sizes, 0)
	require.Nil(t, err)
	packet = packet[:sizes[0]]
	assert.Nil(t, packetTun.Close())

	for range 200 {
		tundev, err := createNetstackTUN(addr)
		require.Nil(t, err)

		var wg sync.WaitGroup
		stopCh := make(chan struct{})
		run := func(fn func()) {
			wg.Go(func() {
				for {
					select {
					case <-stopCh:
						return
					default:
						fn()
					}
				}
			})
		}

		for range 4 {
			conn, err := tundev.GetNetstackNet().DialUDP(nil, &net.UDPAddr{
				IP:   net.ParseIP("10.100.100.1"),
				Port: 3001,
			})
			require.Nil(t, err)
			defer conn.Close()
			run(func() {
				conn.Write([]byte("request"))
			})
		}
		run(func() {
			tundev.Write([][]byte{packet}, 0)
		})

		readDoneCh := make(chan error, 1)
		go func() {
			buf := make([]byte, 1500)
			sizes := make([]int, 1)
			for {
				if _, err := tundev.Read([][]byte{buf}, sizes, 0); err != nil {
					readDoneCh <- err
					return
				}
			}
		}()

		time.Sleep(time.Millisecond)
		assert.Nil(t, tundev.Close())
		assert.Nil(t, tundev.Close())
		time.Sleep(time.Millisecond)
		close(stopCh)
		wg.Wait()

		assert.ErrorIs(t, <-readDoneCh, os.ErrClosed)
		_, err = tundev.Write([][]byte{packet}, 0)
		assert.ErrorIs(t, err, os.ErrClosed)
	}
}

func TestNetstackCloseWithoutReader(t *testing.T) {
	_, addr, err := net.ParseCIDR("10.100.100.2/32")
	require.Nil(t, err)
	tundev, err := createNetstackTUN(addr)
	require.Nil(t, err)

	dialErrCh := make(chan error, 1)
	go func() {
		_, err := tundev.GetNetstackNet().DialTCP(&net.TCPAddr{
			IP:   net.ParseIP("10.100.100.1"),
			Port: 3000,
		})
		dialErrCh <- err
	}()
	time.Sleep(100 * time.Millisecond)

	closeCh := make(chan error, 1)
	go func() {
		closeCh <- tundev.Close()
	}()

	for _, ch := range []chan error{closeCh, dialErrCh} {
		select {
		case err := <-ch:
			if ch == dialErrCh {
				assert.NotNil(t, err)
			} else {
				assert.Nil(t, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("The network stack is still blocked")
		}
	}
}
