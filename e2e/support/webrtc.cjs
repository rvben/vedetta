// Negotiate a loopback call with real media tracks and a controllable sender.
async function answerWebRTC(page, url, { audio = false, video = true } = {}) {
  await page.route(url, async route => {
    const answer = await page.evaluate(async ({ offer, audio, video }) => {
      const peer = new RTCPeerConnection({ iceServers: [] });
      await peer.setRemoteDescription(offer);
      const canvas = document.createElement('canvas');
      const context = canvas.getContext('2d');
      let count = 0;
      setInterval(() => {
        // Hold each color for three frames so capturing every other frame
        // still shows both colors.
        context.fillStyle = Math.floor(count++ / 3) % 2 ? 'red' : 'blue';
        context.fillRect(0, 0, canvas.width, canvas.height);
      }, 100);
      const stream = canvas.captureStream(10);
      const sender = video && peer.addTrack(stream.getVideoTracks()[0], stream);
      // Replacing a track with null can still send one black frame per
      // second. Stop encoding video while leaving the peer connected.
      window.freezePicture = async () => {
        const params = sender.getParameters();
        for (const encoding of params.encodings) encoding.active = false;
        await sender.setParameters(params);
      };
      if (audio) {
        const sound = new AudioContext();
        const dest = sound.createMediaStreamDestination();
        const tone = sound.createOscillator();
        tone.connect(dest);
        tone.start();
        // The production peer assigns audio and video distinct stream IDs.
        const audioSender = peer.addTrack(dest.stream.getAudioTracks()[0], dest.stream);
        window.audioPackets = async () => {
          const stats = await audioSender.getStats();
          return [...stats.values()].find(s => s.type === 'outbound-rtp')?.packetsSent;
        };
        window.startAudio = () => sound.resume();
      }
      await peer.setLocalDescription(await peer.createAnswer());
      if (peer.iceGatheringState !== 'complete') {
        await new Promise(resolve => {
          peer.onicegatheringstatechange = () => {
            if (peer.iceGatheringState === 'complete') resolve();
          };
        });
      }
      return peer.localDescription.toJSON();
    }, { offer: route.request().postDataJSON(), audio, video });
    // Both peers run in this page. Linux WebKit can advertise only an mDNS
    // name that the test runner cannot resolve. Keep the gathered port and
    // send the host candidate over loopback so ICE can reach the sender.
    if (process.platform === 'linux' && page.context().browser().browserType().name() === 'webkit') {
      answer.sdp = answer.sdp.replace(/^a=candidate:.* typ host\b.*$/gm,
        line => line.replace(/ [\w-]+\.local /i, ' 127.0.0.1 '));
    }
    await route.fulfill({ json: answer });
  });
}

module.exports = { answerWebRTC };
