'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const desktopDir = path.resolve(__dirname, '..');
const pkg = JSON.parse(fs.readFileSync(path.join(desktopDir, 'package.json'), 'utf8'));

function renderFpmTemplate(templatePath) {
  const options = {
    executable: pkg.build.linux.executableName,
    sanitizedProductName: pkg.build.productName,
  };
  const raw = fs.readFileSync(templatePath, 'utf8');
  return raw.replace(/\${([a-zA-Z]+)}/g, (_, name) => {
    assert.ok(
      Object.prototype.hasOwnProperty.call(options, name),
      `Unknown electron-builder macro \${${name}} in ${path.basename(templatePath)}`,
    );
    return options[name];
  });
}

test('deb afterInstall and afterRemove templates render cleanly and pass bash -n', () => {
  assert.equal(pkg.build.deb?.afterInstall, 'scripts/linux/after-install.tpl');
  assert.equal(pkg.build.deb?.afterRemove, 'scripts/linux/after-remove.tpl');

  const postinst = renderFpmTemplate(path.join(desktopDir, pkg.build.deb.afterInstall));
  const postrm = renderFpmTemplate(path.join(desktopDir, pkg.build.deb.afterRemove));

  for (const [label, script] of [['postinst', postinst], ['postrm', postrm]]) {
    execFileSync('bash', ['-n'], { input: script, encoding: 'utf8' });
    assert.ok(script.startsWith('#!/bin/bash\n'), `${label} must start with #!/bin/bash`);
  }

  // Exact installed paths and AppArmor 4.0 userns rules (#6274).
  assert.match(postinst, /abi <abi\/4\.0>,/);
  assert.match(
    postinst,
    /profile agentworks-landlock-runner \/opt\/AgentWorks\/resources\/bin\/video-studio-landlock-runner flags=\(unconfined\) \{\s+userns,\s+\}/,
  );
  assert.match(
    postinst,
    /profile agentworks-workspace-server \/opt\/AgentWorks\/resources\/workspace-server flags=\(unconfined\) \{\s+userns,\s+\}/,
  );
  assert.match(postinst, /apparmor_parser -Q/);
  assert.match(postinst, /apparmor_parser -r "\$APPARMOR_PROFILE"/);
  assert.match(postinst, /\/etc\/apparmor\.d\/abi\/4\.0/);

  // postrm unloads and removes the profile on remove/purge only (not upgrade).
  assert.match(postrm, /remove\|purge\|''\)/);
  assert.match(postrm, /apparmor_parser -R "\$APPARMOR_PROFILE"/);
  assert.match(postrm, /rm -f "\$APPARMOR_PROFILE"/);
});
