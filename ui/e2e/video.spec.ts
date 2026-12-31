import { expect, test } from "@playwright/test";

test("the device delivers live video", async ({ page }) => {
  await page.goto("/");
  const video = page.locator("video").first();
  await expect.poll(() => video.evaluate(v => v.videoWidth), { timeout: 30000 }).toBeGreaterThan(0);
  const frames = () =>
    video.evaluate(v => {
      const { totalVideoFrames, droppedVideoFrames } = v.getVideoPlaybackQuality();
      return totalVideoFrames - droppedVideoFrames;
    });
  const first = await frames();
  await expect.poll(frames).toBeGreaterThan(first);
});
