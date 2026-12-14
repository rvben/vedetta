const {chromium} = require('@playwright/test');
const checkLive = require('./live.cjs');
const fs = require('node:fs');

async function run() {
  const url = new URL(process.env.VEDETTA_URL);
  if(url.protocol!=='https:' && !(url.protocol==='http:' && ['127.0.0.1','[::1]'].includes(url.hostname))) throw Error('Use HTTPS or a loopback tunnel');
  const [user, password] = fs.readFileSync(0,'utf8').split(/\r?\n/);
  if (!user || !password) throw Error('Expected username and password on separate lines on stdin');
  const browser = await chromium.launch();
  let active = false;
  try {
    const page = await browser.newPage({serviceWorkers:'block',reducedMotion:'reduce'});
    page.setDefaultTimeout(10000);
    await page.route('**/*', route => new URL(route.request().url()).origin===url.origin ? route.continue() : route.abort());
    await page.goto(url.origin+'/login.html');
    await page.fill('#username',user);
    await page.fill('#password',password);
    await page.locator('#login-form button[type=submit]').click();
    await page.waitForURL(url.origin+'/');
    active = true;
    try {
      await page.waitForSelector('.cam-card');
      await checkLive(page);
    } finally {
      if(active) {
        await page.goto(url.origin+'/');
        const [result] = await Promise.all([page.waitForResponse(r=>r.url()===url.origin+'/api/auth/logout'),
          page.locator('#account-logout-btn').evaluate(b=>b.click())]);
        if(!result.ok()) throw Error('Sign out failed');
      }
    }
  } finally {await browser.close();}
}
run().catch(error=>{console.error(error.name, error.name==='AssertionError' ? error.message : 'Check target and authenticated page'); process.exitCode=1;});
