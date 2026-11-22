import fs from "node:fs";

export async function run(client: { upload(data: Buffer): Promise<string> }) {
  const image = fs.readFileSync("./cat.png");
  console.log(await client.upload(image));
}
