package main

// A simulated UI-automation helper, used to test the wda backend without a device. It serves
// the HTTP routes the backend calls and an MJPEG stream of a moving test picture.
//
//	icast-cli mock-wda PORT [LOGFILE]        (API on PORT, MJPEG on PORT+1)
//	ICAST_BACKEND=wda ICAST_WDA_URL=http://127.0.0.1:PORT ICAST_WDA_MJPEG_URL=http://127.0.0.1:PORT+1 icast-cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

func cmdMockWDA(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: icast-cli mock-wda PORT [LOGFILE]")
		return 64
	}
	port, _ := strconv.Atoi(args[0])
	var logw io.Writer = io.Discard
	if len(args) > 1 {
		f, err := os.Create(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer f.Close()
		logw = f
	}
	var mu sync.Mutex
	record := func(r *http.Request) {
		var v any
		json.NewDecoder(r.Body).Decode(&v)
		b, _ := json.Marshal(v)
		mu.Lock()
		fmt.Fprintf(logw, "%s %s %s\n", r.Method, r.URL.Path, b)
		mu.Unlock()
	}
	api := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		json.NewEncoder(w).Encode(map[string]any{"value": v, "sessionId": "MOCK"})
	}
	api.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]any{"ready": true}) })
	api.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"sessionId": "MOCK", "capabilities": map[string]any{}})
	})
	api.HandleFunc("/session/MOCK/window/size", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"width": 390, "height": 844})
	})
	api.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { // every input route
		record(r)
		reply(w, nil)
	})

	stream := http.NewServeMux()
	stream.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=--BoundaryString")
		fl, _ := w.(http.Flusher)
		img := image.NewRGBA(image.Rect(0, 0, 585, 1266)) // odd width on purpose
		for n := 0; ; n++ {
			for y := 0; y < 1266; y++ {
				for x := 0; x < 585; x++ {
					c := color.RGBA{uint8(x / 3), uint8(y / 5), 90, 255}
					if d := y - (n*12)%1266; d >= 0 && d < 60 {
						c = color.RGBA{255, 255, 255, 255}
					}
					img.SetRGBA(x, y, c)
				}
			}
			var buf bytes.Buffer
			jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60})
			_, err := fmt.Fprintf(w, "--BoundaryString\r\nContent-type: image/jpeg\r\nContent-Length: %d\r\n\r\n", buf.Len())
			if err == nil {
				_, err = w.Write(buf.Bytes())
			}
			if err != nil {
				return
			}
			io.WriteString(w, "\r\n")
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(66 * time.Millisecond):
			}
		}
	})
	go http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port+1), stream)
	fmt.Fprintf(os.Stderr, "mock WDA: API on 127.0.0.1:%d, MJPEG on 127.0.0.1:%d\n", port, port+1)
	if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), api); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
