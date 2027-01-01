import { t } from "@lingui/core/macro";

/** The browser cuts it square before it is sent. Which way up a photo is, and HEIC, are its business too. */
export async function squarePicture(file: File): Promise<Blob> {
  const unusable = () => new Error(t`这张图片用不了，请换一张 PNG 或 JPEG`);
  const img = await createImageBitmap(file).catch(() => { throw unusable(); });
  const side = Math.min(img.width, img.height), canvas = document.createElement("canvas");
  canvas.width = canvas.height = 256;
  const paint = canvas.getContext("2d")!;
  paint.fillStyle = "#fff";
  paint.fillRect(0, 0, 256, 256);
  paint.drawImage(img, (img.width - side) / 2, (img.height - side) / 2, side, side, 0, 0, 256, 256);
  return new Promise((done, fail) => canvas.toBlob((b) => b ? done(b) : fail(unusable()), "image/jpeg", 0.92));
}
