package media

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"testing"
)

func TestHLSServer(t *testing.T) {
	const testFile = "/tmp/test_garage.mp4"
	if _, err := os.Stat(testFile); err != nil {
		t.Skip("no test file")
	}
	if os.Getenv("HLS_SERVE") == "" {
		t.Skip("set HLS_SERVE=1")
	}

	var cache HLSCache
	playlist, err := cache.Playlist([]string{testFile}, []string{"/seg"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	http.HandleFunc("/test.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprint(w, playlist)
	})
	http.HandleFunc("/seg/hls/init.mp4", func(w http.ResponseWriter, r *http.Request) {
		version := r.URL.Query().Get("v")
		data, err := cache.ReadInit(testFile, &version)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Write(data)
	})
	http.HandleFunc("/seg/hls/", func(w http.ResponseWriter, r *http.Request) {
		var segNum int
		fmt.Sscanf(r.URL.Path, "/seg/hls/%d", &segNum)
		version := r.URL.Query().Get("v")
		data, err := cache.ReadSegment(testFile, segNum, &version)
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Write(data)
	})
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!DOCTYPE html><html><head>
<script src="https://cdn.jsdelivr.net/npm/hls.js@1"></script>
</head><body>
<video id="v" controls muted autoplay playsinline style="width:100%;max-width:800px"></video>
<pre id="log" style="color:lime;background:#111;padding:10px;font-size:11px;max-height:400px;overflow:auto"></pre>
<script>
var v=document.getElementById('v'),lg=document.getElementById('log');
function L(m){lg.textContent+=m+'\n';}
if(typeof Hls!=='undefined'&&Hls.isSupported()){
  L('hls.js v'+Hls.version);
  var h=new Hls();h.loadSource('/test.m3u8');h.attachMedia(v);
  h.on(Hls.Events.MANIFEST_PARSED,function(){L('MANIFEST OK');v.play();});
  h.on(Hls.Events.FRAG_LOADING,function(e,d){L('LOAD sn='+d.frag.sn);});
  h.on(Hls.Events.FRAG_LOADED,function(e,d){L('DONE sn='+d.frag.sn);});
  h.on(Hls.Events.ERROR,function(e,d){L('ERR '+d.details+' fatal='+d.fatal);});
}else if(v.canPlayType('application/vnd.apple.mpegurl')){
  L('Native HLS');v.src='/test.m3u8';v.play();
  v.addEventListener('error',function(){L('ERR '+v.error.code+' '+(v.error.message||''));});
}else{L('No HLS');}
</script></body></html>`)
	})

	t.Log("http://localhost:8765 (garage)")
	log.Fatal(http.ListenAndServe(":8765", nil))
}
