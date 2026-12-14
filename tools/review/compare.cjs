// Approved screenshots and render fixtures stay outside version control.
const {chromium} = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

async function compare(before, after) {
  const files = dir => fs.readdirSync(dir).filter(name => name.endsWith('.png')).sort();
  const names = files(before);
  assert.ok(names.length, 'No approved screenshots');
  assert.deepEqual(files(after), names, 'Missing or unexpected screenshots');
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    const read = (dir, name) => fs.readFileSync(path.join(dir, name)).toString('base64');
    async function difference(a,b) {
      return page.evaluate(async pair => {
        const [left,right] = await Promise.all(pair.map(async data => {
          const image = new Image();
          image.src = 'data:image/png;base64,' + data;
          await image.decode();
          const canvas = document.createElement('canvas');
          canvas.width = image.width;
          canvas.height = image.height;
          const ctx = canvas.getContext('2d',{willReadFrequently:true});
          ctx.drawImage(image,0,0);
          return ctx.getImageData(0,0,image.width,image.height);
        }));
        if (left.width !== right.width || left.height !== right.height) return 1;
        let changed = 0;
        for(let i=0; i<left.data.length; i+=4) {
          for(let c=0; c<4; c++) {
            if (Math.abs(left.data[i+c]-right.data[i+c])>24) {changed++;break;}
          }
        }
        return changed / (left.width*left.height);
      },[a,b]);
    }
    const control = read(before,names[0]);
    assert.equal(await difference(control,control),0);
    assert.ok(await difference(control,read(before,names.at(-1))) > 0.005,'Controls must be distinct');
    for (const name of names) {
      const fraction = await difference(read(before,name), read(after,name));
      if (fraction > 0.005) {
        console.error(name, (fraction*100).toFixed(2)+'% changed');
        process.exitCode = 1;
      }
    }
    console.log(names.length,'screenshots compared');
  } finally { await browser.close(); }
}

compare(...process.argv.slice(2)).catch(err => {console.error(err.message); process.exitCode=1;});
