import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { casStatus } from "../src/video/timing";
import VideoCasCanvas from "../src/components/VideoCasCanvas";

export async function mount() {
  const source = document.createElement("canvas");
  source.width = 160;
  source.height = 90;
  const ctx = source.getContext("2d");
  ctx.fillStyle = "#ef8031";
  ctx.fillRect(0, 0, 160, 45);
  ctx.fillStyle = "#4040bf";
  ctx.fillRect(0, 45, 160, 45);

  const video = document.createElement("video");
  video.muted = true;
  video.srcObject = source.captureStream(0);
  await video.play();
  video.pause(); // No further frames to hide a missing repaint.

  const root = createRoot(document.getElementById("root"));
  const onReady = () => {
    document.body.dataset.ready = "yes";
    window.statusAtReady = { ...casStatus.get(video) };
  };
  const onUnavailable = () => delete document.body.dataset.ready;
  const update = (scale, brightness, display = false) => {
    const size = { width: 160 * scale, height: 90 * scale };
    const host = document.getElementById("root");
    host.style.width = size.width + "px";
    host.style.height = size.height + "px";
    root.render(
      <VideoCasCanvas
        video={video}
        displaySize={display ? size : undefined}
        sharpness={0.5}
        saturation={1}
        brightness={brightness}
        contrast={1}
        onReady={onReady}
        onUnavailable={onUnavailable}
      />,
    );
  };
  update(1, 1);
  window.update = (...args) => flushSync(() => update(...args));
}
