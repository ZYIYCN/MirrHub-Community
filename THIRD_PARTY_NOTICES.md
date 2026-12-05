# Third-Party Notices

MirrHub includes third-party software under its respective license. The MirrHub
license in `LICENSE` does not replace or restrict the license below.

## liquidGL

- Project: liquidGL - Liquid Glass powered by WebGPU/WebGL
- Author and copyright holder: NaughtyDuk
- Upstream: https://github.com/naughtyduk/liquidGL
- Project site: https://liquidgl.naughtyduk.com
- Upstream revision used for verification: `88f681ab7035fd55b04f63edff1841e32c4199e9`
- Vendored file: `web/vendor/liquidGL.js`
- License: MIT

The vendored script contains small MirrHub integration changes: the upstream
browser-global wrapper is assigned to an ES module value, execution returns
early when `window` is unavailable, and the liquidGL object is exported as the
default module export. The liquidGL implementation otherwise remains upstream
code. No content from liquidGL's upstream `assets/` directory is included in
MirrHub.

The upstream copyright and permission notice follows:

```text
MIT License

Copyright (c) NaughtyDuk

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Upstream asset exclusion

The liquidGL upstream license additionally states that its MIT License applies
only to that project's source code in the `scripts/` and `package/`
directories. It does not cover the upstream `assets/` directory, including its
audio and font files, which are provided for demonstration purposes and may
not be copied, redistributed, or reused without separate permission from
their respective rights holders. MirrHub does not redistribute those assets.

The unabridged upstream notice is also retained alongside the vendored script
at `web/vendor/liquidGL.LICENSE`.

## go-webview2 and go-winloader

The Windows desktop manager uses `github.com/jchv/go-webview2`, an MIT-licensed
Go binding for Microsoft Edge WebView2. Copyright (c) 2020 John Chadwick; some
portions Copyright (c) 2017 Serge Zaitsev. Its embedded WebView2 loader uses
`github.com/jchv/go-winloader`, distributed under the ISC license. The full
license texts are available in the respective upstream repositories:

- https://github.com/jchv/go-webview2/blob/master/LICENSE
- https://github.com/jchv/go-winloader

The Windows bundles also include `adb.exe` and its Windows support libraries
from Google's Android SDK Platform-Tools. Their upstream license and notice
files are copied into the Windows bundle when provided with the official
Platform-Tools archive. Platform-Tools is distributed by Google as part of the
Android SDK; see https://developer.android.com/tools/releases/platform-tools.

The go-winloader notice follows:

```text
ISC License

Copyright © 2021, John Chadwick <john@jchw.io>

Permission to use, copy, modify, and/or distribute this software for any purpose
with or without fee is hereby granted, provided that the above copyright notice
and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES WITH
REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY AND
FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY SPECIAL, DIRECT, INDIRECT,
OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE,
DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS
ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS
SOFTWARE.
```

The go-webview2 MIT notice follows:

```text
MIT License

Copyright (c) 2020 John Chadwick
Some portions Copyright (c) 2017 Serge Zaitsev

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
