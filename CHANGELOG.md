# Changelog

## [0.8.0](https://github.com/wen-templari/nanoflare/compare/v0.7.0...v0.8.0) (2026-12-28)


### Features

* add authenticated worker request command ([8640f89](https://github.com/wen-templari/nanoflare/commit/8640f89d5fa1022856149814c5e54f272b10f627))
* add authenticated worker request command ([cee6eae](https://github.com/wen-templari/nanoflare/commit/cee6eaef931e5340ad5f1e7eb04a76a1168e115d))
* add background object storage bucket deletion jobs ([65d19db](https://github.com/wen-templari/nanoflare/commit/65d19db46218829b2a109cd7d0cdb52f82de18b3)), closes [#122](https://github.com/wen-templari/nanoflare/issues/122)
* add Cloudflare-aligned outbound Workers support ([60649ff](https://github.com/wen-templari/nanoflare/commit/60649ffd1933df48f4da59a1ba169154986ec509))
* add Cloudflare-aligned outbound Workers support ([f177b48](https://github.com/wen-templari/nanoflare/commit/f177b486c0016545d288a37196943068f17e331e))
* add deployment retention and durable object cleanup ([4162a26](https://github.com/wen-templari/nanoflare/commit/4162a26cd46f73091bfbc5c14bed6bb342d23bf2))
* add deployment retention and durable object cleanup ([b2015b5](https://github.com/wen-templari/nanoflare/commit/b2015b5db02ff6aa6b2ec8c7c68c233a309ab3f8))
* add Nanoflare stack overview dashboard ([4b35750](https://github.com/wen-templari/nanoflare/commit/4b35750da1bb4424c3dec977aa76d8b6eeb51963))
* add object bucket quotas and signed transfers ([5616428](https://github.com/wen-templari/nanoflare/commit/56164285c661ddea95c639413d56e672a1b24f27))
* add object bucket quotas and signed transfers ([29b8786](https://github.com/wen-templari/nanoflare/commit/29b8786a0b6b12f31090d98156db1696bf4b5c3d))
* embed Worker ingress and HTTP egress in nanoflared and remove Traefik ([ca69977](https://github.com/wen-templari/nanoflare/commit/ca699770b7f1d1f33566062cff6563a7267fb706))
* empty object storage buckets without a bound Worker ([98c1589](https://github.com/wen-templari/nanoflare/commit/98c1589337380c7569d161b4578604eca12492d9))
* enforce SQLite database size limits ([d7bbf49](https://github.com/wen-templari/nanoflare/commit/d7bbf494258c4da938ed345fec66169792c18e20))
* enforce SQLite database size limits ([8045661](https://github.com/wen-templari/nanoflare/commit/80456612579cc4af1e1981b00627020759e61fc0))
* make asset upload quotas independently configurable ([7974a40](https://github.com/wen-templari/nanoflare/commit/7974a40433df45a47ea4c7c2d39590b08b9cf7f1))
* make the active asset upload session limit configurable ([14d61c2](https://github.com/wen-templari/nanoflare/commit/14d61c2ed98b85f0cc604ef382b4e288a2a8f0b9))
* make the asset upload staging budget configurable ([0e9aec1](https://github.com/wen-templari/nanoflare/commit/0e9aec1dacb412cc7e4b78310964a7fc47a52d13))
* support current Wrangler and Cloudflare CLI deployments ([071d3a8](https://github.com/wen-templari/nanoflare/commit/071d3a8467335109d4be885cd036788ee0c76e11))
* support current Wrangler and Cloudflare CLI deployments ([46cb51a](https://github.com/wen-templari/nanoflare/commit/46cb51abf66c952a4c55eb9d38e536965731b81d))
* support S3 storage with the AWS SDK ([7b7d71f](https://github.com/wen-templari/nanoflare/commit/7b7d71fc74b313395b6dbba6373434a1c7ce0b8d))
* support S3 storage with the AWS SDK ([6d03d55](https://github.com/wen-templari/nanoflare/commit/6d03d556ffd4ddb3c9defb252ac98ecbca5d4341))
* support virtual-hosted S3 bucket addressing ([0e87750](https://github.com/wen-templari/nanoflare/commit/0e877504d92ad752ea912cc0958d9cc3b883b92a))
* support virtual-hosted S3 bucket addressing ([ec29271](https://github.com/wen-templari/nanoflare/commit/ec2927132ceee816cd55e57588cd7ce8b695fb84))
* support Worker observability and source maps ([fa9c0e5](https://github.com/wen-templari/nanoflare/commit/fa9c0e5fb8a74fea6e1b8c5e22fb55861b081fb5))
* support Worker observability and source maps ([15ea32d](https://github.com/wen-templari/nanoflare/commit/15ea32d8b6f7c43ee99f211e69d9be0e24b0c56b))
* use Cloudflare starters for frontend projects ([1e3d05b](https://github.com/wen-templari/nanoflare/commit/1e3d05b970a48f4a1ad84e17068678dabbfa96e0))
* use Cloudflare starters for frontend projects ([4a77674](https://github.com/wen-templari/nanoflare/commit/4a77674957005c367c7fc86c37b07dd638bcf023))


### Bug Fixes

* abort unfinished uploads when deleting buckets ([335f567](https://github.com/wen-templari/nanoflare/commit/335f567cf6ddbeaf73bfe157fe6653336eae2d86))
* abort unfinished uploads when deleting buckets ([144e349](https://github.com/wen-templari/nanoflare/commit/144e34986c1345ebd3a408e00ed94cecbd07667d))
* bound generated Worker hostnames to DNS limits ([0baffbf](https://github.com/wen-templari/nanoflare/commit/0baffbfda8dd1a31a052d465b07a6be0e1255ddc))
* bound retained asset upload staging storage ([85d3842](https://github.com/wen-templari/nanoflare/commit/85d3842293b38556b579eaa88ef6c42ecb87cf59))
* enable TLS sockets for ordinary Workers ([804c1a0](https://github.com/wen-templari/nanoflare/commit/804c1a0a5a39e00cfedb75909d4f040541ca571b))
* enable TLS sockets for ordinary Workers ([86340ee](https://github.com/wen-templari/nanoflare/commit/86340eec990f2f874f94e981087fdb410937e041))
* make the dispatch wall timeout configurable ([83a44db](https://github.com/wen-templari/nanoflare/commit/83a44dbf1dda94a45a8e9c2fd3c879dc9fc12448))
* make the dispatch wall timeout configurable ([2378b87](https://github.com/wen-templari/nanoflare/commit/2378b8739221c51d7adb710de52b947294d59327))
* make Worker response header timeouts configurable ([9347697](https://github.com/wen-templari/nanoflare/commit/9347697fee6cb6e46501db76eac6f36313d2dab9))
* make Worker response header timeouts configurable ([ce59ff6](https://github.com/wen-templari/nanoflare/commit/ce59ff6c452c3e6c405785b9b2d470819057037e))
* protect dispatch leases and in-flight uploads during deployment cleanup ([342f5f9](https://github.com/wen-templari/nanoflare/commit/342f5f9b4f13cac846cc1426fb141f5dc3b883ee))
* reconcile object quotas in the background and unlock storage I/O ([4664384](https://github.com/wen-templari/nanoflare/commit/466438416ad156f3598d78a70cc31a6c649c58a3))
* release dispatch roots after outbound work drains ([c257e4c](https://github.com/wen-templari/nanoflare/commit/c257e4c99a07ca4a8b5cf6adaa36e91dac41dc7b))
* release quota for consumed asset upload sessions ([d410dd1](https://github.com/wen-templari/nanoflare/commit/d410dd1cdfb9a405c12101025af6d742f851bb37))
* release quota for consumed asset upload sessions ([57dd499](https://github.com/wen-templari/nanoflare/commit/57dd499e39b5ba1cc8c4bd978593f635f1c33b11))
* scope object quota accounting and finalize multipart uploads in place ([96d0550](https://github.com/wen-templari/nanoflare/commit/96d05502e6ef2b2512e93743679a3377ac6e4d2c))
* settle confirmed object PUT outcomes after disconnect ([faa743d](https://github.com/wen-templari/nanoflare/commit/faa743db66608afdadfe5f197d9376e4e1370ccc))
* stream deployment uploads and raise size limits ([2f77f83](https://github.com/wen-templari/nanoflare/commit/2f77f83d65386cfa88bf5265e6a9c4b06664125a))
* stream deployment uploads and raise size limits ([020fa57](https://github.com/wen-templari/nanoflare/commit/020fa578c28b9080df7936e31d06749ed7ea1d2c))
* support Wrangler ordinary Worker redeployment ([eea6db4](https://github.com/wen-templari/nanoflare/commit/eea6db4d47a817d6ce6514128ad0b5a56fa4e270))
* support Wrangler ordinary Worker redeployment ([462551f](https://github.com/wen-templari/nanoflare/commit/462551f75d97382cfcba625062452b996c56eaae))
* unregister nanoflared cleanup participants on startup and server failures ([633cede](https://github.com/wen-templari/nanoflare/commit/633cedec4b8fe35f37ce66446549dcd69a882b8e))
* unregister nanoflared cleanup participants on startup and server failures ([a20c910](https://github.com/wen-templari/nanoflare/commit/a20c910ed4a9e5e2019651414b24f563d503317d)), closes [#121](https://github.com/wen-templari/nanoflare/issues/121)

## [0.7.0](https://github.com/wen-templari/nanoflare/compare/v0.6.1...v0.7.0) (2026-10-29)


### Features

* add opt-in TCP and TLS sockets for WFP scripts ([38a3b99](https://github.com/wen-templari/nanoflare/commit/38a3b99b246dfb02b3291ab26a42f9f31ed8ea1d))
* add opt-in TCP and TLS sockets for WFP scripts ([e024569](https://github.com/wen-templari/nanoflare/commit/e024569ec7dc778a01b8947f78a0815091399bfd))
* align resource resolution with Wrangler and reuse active bindings ([3307258](https://github.com/wen-templari/nanoflare/commit/33072585698de11a40a4ec8f7b0a3d289370ad3d))
* migrate to the Cloudflare Vite plugin ([5f280da](https://github.com/wen-templari/nanoflare/commit/5f280da4e669bebfd78aa89f4216614417de1e51))


### Bug Fixes

* answer native Worker DNS through platform resolvers ([1dc2b69](https://github.com/wen-templari/nanoflare/commit/1dc2b69eca0d2e6e5428bb15ce44cfadc6033dd1))
* back off browser session lease polling ([c9659b8](https://github.com/wen-templari/nanoflare/commit/c9659b82fa81160c0b6c1e9755e795a2c63640cd))
* deny WFP link-local destinations by default ([098b18e](https://github.com/wen-templari/nanoflare/commit/098b18eee53e979cdf7ed6eac07417e2021ed942))
* guard WFP socket access to platform networks ([e40d76b](https://github.com/wen-templari/nanoflare/commit/e40d76b307bdc14ca821bc53320390d202d1866a))
* harden namespace DNS compilation and broker errors ([73c048f](https://github.com/wen-templari/nanoflare/commit/73c048fd78d1882736209a133fc3993891de8174))
* keep accepted OIDC identity during pending refresh ([2c26d6a](https://github.com/wen-templari/nanoflare/commit/2c26d6aa8fb4129a408e63645bba3c3b7db71317))
* persist and refresh worker OIDC browser sessions ([5ed437a](https://github.com/wen-templari/nanoflare/commit/5ed437aae889f1655d7bf5e7322c540c3955af24))
* persist and refresh worker OIDC browser sessions ([4aece7d](https://github.com/wen-templari/nanoflare/commit/4aece7ddc2d507ae2da1083265e60d9b33b4adfd))
* preserve DNS record APIs and narrow DoH interception ([2f403d5](https://github.com/wen-templari/nanoflare/commit/2f403d5b7db580881a5994a9f349265c2ba1f6be))
* preserve module syntax and isolate DNS compiler failures ([3c64ead](https://github.com/wen-templari/nanoflare/commit/3c64ead5084b5c6506047113d2de28287069c29b))
* preserve OIDC compatibility and harden browser session refresh ([32bf975](https://github.com/wen-templari/nanoflare/commit/32bf97579e32ad159e79b0e8eaed22b9a2543b0e))
* preserve OIDC sessions during JWKS reload cooldown ([ac8a0e7](https://github.com/wen-templari/nanoflare/commit/ac8a0e79b07ca68bae288661a49107463248249f))
* preserve private DNS record fidelity ([dfe1794](https://github.com/wen-templari/nanoflare/commit/dfe179479a21ec1c6454e8df9bba2e92d1e9255c))
* preserve private DNS record fidelity ([67e1151](https://github.com/wen-templari/nanoflare/commit/67e1151481326251ff7268010e9b1c9e63c7657b))
* preserve uploaded source during DNS import adaptation ([2653d18](https://github.com/wen-templari/nanoflare/commit/2653d186b80f5450a27c4265b79bc3d430bd12d7))
* raise WFP invocation subrequest budget to 10,000 ([966adc8](https://github.com/wen-templari/nanoflare/commit/966adc855cee584d57380199ba539e18e477a4d0))
* raise WFP invocation subrequest budget to 10,000 ([2d2028b](https://github.com/wen-templari/nanoflare/commit/2d2028b907f81c7e1aa1931b25495f97b2a46c04))
* rate-limit forced JWKS reloads ([865e3fd](https://github.com/wen-templari/nanoflare/commit/865e3fd3627f6922e565b187ced8ce2eb065b5eb))
* recover browser sessions with short refresh leases ([5eee417](https://github.com/wen-templari/nanoflare/commit/5eee41764c1d74db16ebbde8b0dbcd48e4534656))
* recover expired pending OIDC identity tokens ([7eacef0](https://github.com/wen-templari/nanoflare/commit/7eacef0a38de881c6ba65dc6d4c198ca347a1cf9))
* recover OIDC key rotation and bound optional identity lookup ([0da58ea](https://github.com/wen-templari/nanoflare/commit/0da58ea21d7d6796f8ca86cddc8d296efb310ea3))
* retain accepted credentials from existing browser records ([745e9ee](https://github.com/wen-templari/nanoflare/commit/745e9eea3616a206effc2a864370502191aaf486))
* return 401 for unknown OIDC signing keys ([ce6ad80](https://github.com/wen-templari/nanoflare/commit/ce6ad8049f8cbb16786a01c45244f985cfa73a68))
* route native Worker DNS through platform resolvers ([8d9777b](https://github.com/wen-templari/nanoflare/commit/8d9777baa65bf6af29256690199342762b84b5ab))
* surface dynamic runtime errors and preserve fetch cancellation ([94d779f](https://github.com/wen-templari/nanoflare/commit/94d779fa32bc8384f6f60eacb4a7e1f2861da591))
* surface dynamic runtime errors and preserve fetch cancellation ([6237afb](https://github.com/wen-templari/nanoflare/commit/6237afbebc1a31a42f211bcb1722fa7d68fbb6b9))
* use platform default DNS for dynamic namespace scripts ([f0c3992](https://github.com/wen-templari/nanoflare/commit/f0c39925c667e9fc9c85549dae8f910758e99b13))

## [0.6.1](https://github.com/wen-templari/nanoflare/compare/v0.6.0...v0.6.1) (2026-10-26)


### Bug Fixes

* preserve HTTP origin identity through pinned proxy tunnels ([bd6a1a7](https://github.com/wen-templari/nanoflare/commit/bd6a1a7dbbe4c88cc996b9a0debbeaff60b93a1c))
* preserve pipelined named export getters across dispatch ([320c222](https://github.com/wen-templari/nanoflare/commit/320c2227b7eeac1ab74b8f15dce87be24e6bff6a))
* preserve pipelined named export getters across dispatch ([17902a6](https://github.com/wen-templari/nanoflare/commit/17902a635f2662f18379daf2cae9a3b4e6ef4ce4))
* preserve public HTTPS URLs in dynamic dispatcher ([47cc43e](https://github.com/wen-templari/nanoflare/commit/47cc43eaa2043e767be486fc2d781cf906d3bf4a))
* preserve public URL scheme in dynamic dispatcher ([5bc4994](https://github.com/wen-templari/nanoflare/commit/5bc4994d2ec826274e36c98237fc97b9c70aaf39))
* preserve Worker access identity headers ([e87c6c7](https://github.com/wen-templari/nanoflare/commit/e87c6c7f8f9e652476a14b7681d356a85031567f))
* preserve Worker access identity headers ([f382448](https://github.com/wen-templari/nanoflare/commit/f382448cb6385e480ab08f8107a249990c7b441e))
* prevent forged Worker identity headers ([ac897e8](https://github.com/wen-templari/nanoflare/commit/ac897e85b662293b68e5bcea78572604e08f20e1))
* scope dispatch namespace requests to the active organization ([f5862fa](https://github.com/wen-templari/nanoflare/commit/f5862fa7fbafeed1e70fb6ba4d5f477fb9ce2fcb))
* scope dispatch namespace requests to the active organization ([2ddcdef](https://github.com/wen-templari/nanoflare/commit/2ddcdef8d0a5d625dfc60deb690d4c099e2562b6))
* support trusted proxy DNS resolution for Worker egress ([fc0f791](https://github.com/wen-templari/nanoflare/commit/fc0f791d11c5101b85d55f85b2f545656dc3e6f4))
* support trusted proxy DNS resolution for Worker egress ([67d9669](https://github.com/wen-templari/nanoflare/commit/67d96692852689ada77fac22c121f113aa964570))

## [0.6.0](https://github.com/wen-templari/nanoflare/compare/v0.5.0...v0.6.0) (2026-10-23)


### Features

* add trusted Workers for Platforms support ([e195970](https://github.com/wen-templari/nanoflare/commit/e19597055cfa72c9dd6974b910efb353aa345cf4))
* isolate Worker revision publication across the platform ([02c65a8](https://github.com/wen-templari/nanoflare/commit/02c65a80624c78693a6599c78212c36f215cfcb5))
* publish worker revisions without restarting the shared runtime ([3de3642](https://github.com/wen-templari/nanoflare/commit/3de364261dedea19ea5a917d080ee873eb2d2344))
* support Cloudflare-compatible dispatcher uploads ([543fbaa](https://github.com/wen-templari/nanoflare/commit/543fbaae7cd3831cbd9fd23fbac43e80dbcf2482))
* support configuration-only worker variable updates ([55d304e](https://github.com/wen-templari/nanoflare/commit/55d304e880b1cddfb4c2432afb20c1b29a9dc401)), closes [#50](https://github.com/wen-templari/nanoflare/issues/50)
* support custom DNS for Node.js workers ([8c94576](https://github.com/wen-templari/nanoflare/commit/8c945768c8a17ef51b2d7990885c13aed3b17694))
* support updating worker hostnames ([6b3321a](https://github.com/wen-templari/nanoflare/commit/6b3321a48ca392d27ce204e0f1fd867f3a7fdc7e)), closes [#48](https://github.com/wen-templari/nanoflare/issues/48)
* unify Worker configuration with Cloudflare format ([7407b14](https://github.com/wen-templari/nanoflare/commit/7407b1435236e17ae2b388f2deedbda5a41b4b65))
* unify worker execution with shared workerd and Unix sockets ([3a4adde](https://github.com/wen-templari/nanoflare/commit/3a4adde363228667875d0eb002884998a8d9c8fd))
* verify WFP with official Cloudflare examples ([8495c74](https://github.com/wen-templari/nanoflare/commit/8495c74cf5a7f23b3193cd9fa046847725375b99))


### Bug Fixes

* cap worker compatibility dates ([6d6fafd](https://github.com/wen-templari/nanoflare/commit/6d6fafd697c788d7ef8d50314b5c08b704dfdae9))
* cap worker compatibility dates ([2fd0a3d](https://github.com/wen-templari/nanoflare/commit/2fd0a3d16ed5617ddff65a7a7c77c78a9796ce86))
* clarify invite authentication errors ([265bb36](https://github.com/wen-templari/nanoflare/commit/265bb36a9a0def38d4d0f41221f07fe0375c560c))
* include namespace permissions in UI token scope selector ([6c4d818](https://github.com/wen-templari/nanoflare/commit/6c4d818252b6e478db8e5d89b0f04616c721cf8f))
* include namespace permissions in UI token scope selector ([86468d7](https://github.com/wen-templari/nanoflare/commit/86468d7a49e9a8f51fdb7dbe0031406c1f744bbb))
* isolate invalid Worker revisions during runtime restoration ([3dba893](https://github.com/wen-templari/nanoflare/commit/3dba893cfe1009be4d9b8b8119bfa06b5700c978))
* isolate invalid Worker revisions during runtime restoration ([a104485](https://github.com/wen-templari/nanoflare/commit/a1044853c27072732edeadefa472f5d32cb144b9))
* move WFP execution consent to administrator configuration ([bdb36d3](https://github.com/wen-templari/nanoflare/commit/bdb36d378b6a56ecc42dbf32f81e7330c52ddbee))
* preserve public worker request URLs ([5baf7de](https://github.com/wen-templari/nanoflare/commit/5baf7de834dd12cbdecf6f3b213c8b88ab2b083d))
* proxy Cloudflare compatibility API through UI nginx ([fe723f1](https://github.com/wen-templari/nanoflare/commit/fe723f1f84c8d77ad63cf223534f9910f42c80f9))
* proxy Cloudflare compatibility API through UI nginx ([d585e19](https://github.com/wen-templari/nanoflare/commit/d585e1902239bb522441b6de0d790bdee4cb3340))
* reserve runtime ports during startup ([2b848fe](https://github.com/wen-templari/nanoflare/commit/2b848fedcc3d0ea32b78542b0290902ec71b9f32))
* resolve DNS promises shim dependency ([b712927](https://github.com/wen-templari/nanoflare/commit/b712927fd020e03b47223f5e238ccc0e6ca04cd2))
* resolve DNS shims from nested worker modules ([28aa202](https://github.com/wen-templari/nanoflare/commit/28aa2025fab39240f2b5939bf748cde568061376))
* resolve DNS shims from nested worker modules ([26d6ab4](https://github.com/wen-templari/nanoflare/commit/26d6ab47247059ed376625c0a149ff3faad2303f))
* reuse runtime ports after allocator wraps ([feea252](https://github.com/wen-templari/nanoflare/commit/feea2523b780de431e67ee4cbc0f79ca055a82bd))
* reuse runtime ports after allocator wraps ([96deaaf](https://github.com/wen-templari/nanoflare/commit/96deaafaede4db7d40369d2367f720247cf48c27))
* scope dynamic resource authority to revision grants ([c6d7af3](https://github.com/wen-templari/nanoflare/commit/c6d7af306f783ad321b5d308632c98535a992479))
* sign in existing users from invite links ([75d0fc0](https://github.com/wen-templari/nanoflare/commit/75d0fc001303a679a6410d2fe095aca9df909ec1))
* sign in existing users from invite links ([ba2c57d](https://github.com/wen-templari/nanoflare/commit/ba2c57d936d8334778f5dc969543f8e2f3c5dd6d))
* tolerate null deployment storage bindings during deletion ([a7de4be](https://github.com/wen-templari/nanoflare/commit/a7de4be68053e49bb442d5936012b63f3210cb62))
* tolerate null deployment storage bindings during deletion ([4b1c935](https://github.com/wen-templari/nanoflare/commit/4b1c935dcfafb49e484c0dabae9e2afb03a53bd9))
* use SSO for organization invites ([1caa3b2](https://github.com/wen-templari/nanoflare/commit/1caa3b28c556bca570b0d3e2715145ff33221db8))
* validate compatibility publications without aborting active generations ([34eb3ac](https://github.com/wen-templari/nanoflare/commit/34eb3ac7b41a7f63f52ef92143bbf4e224f3f476))

## [0.5.0](https://github.com/wen-templari/nanoflare/compare/v0.4.0...v0.5.0) (2026-08-29)


### Features

* add gateway tracing and reduce request latency ([f5481a1](https://github.com/wen-templari/nanoflare/commit/f5481a11cfadbea6b4181c9e538088e5884a8d64))
* add MCP worker templates ([c25d62d](https://github.com/wen-templari/nanoflare/commit/c25d62df02d397c7ebcff11951ce98d5fcb74e11))
* add OAuth MCP calculator example ([051af17](https://github.com/wen-templari/nanoflare/commit/051af1792a58788bc57dfa367d05f86950c9d535))
* add OAuth provider KV and MCP templates ([607374f](https://github.com/wen-templari/nanoflare/commit/607374f4f73f1e6d4f2fc0ba1f46e92c301e27b6))
* support OAuth provider KV operations ([8eaa9d4](https://github.com/wen-templari/nanoflare/commit/8eaa9d471c0d4aacefc050cf3759bd9839c6df6a))


### Bug Fixes

* bound duration telemetry storage ([70da06e](https://github.com/wen-templari/nanoflare/commit/70da06eca6d75da808fc23ec1c9b099c042e5e81))
* cache worker runtime deployments ([3c84335](https://github.com/wen-templari/nanoflare/commit/3c84335f13ad8a68f57d1ec06c9f71be50013d3d))
* preserve worker redirects in gateway ([761a407](https://github.com/wen-templari/nanoflare/commit/761a40706f216df5ef5ca467116d6a963c0105a9))
* prevent repeated worker output identity markers ([5e234d3](https://github.com/wen-templari/nanoflare/commit/5e234d3323c32f08a6a99aac26e246c20b456370))
* prevent repeated worker output identity markers ([bcc9dd0](https://github.com/wen-templari/nanoflare/commit/bcc9dd0c6d2f66cd64d13fc4b87d8785773fd05b))
* raise worker deployment size limit ([3d76f0d](https://github.com/wen-templari/nanoflare/commit/3d76f0dcb79149ae9bafa0a695f3791cc977f1b4))
* scope worker log identity to async context ([cbe1af7](https://github.com/wen-templari/nanoflare/commit/cbe1af7060da77a853908c6d3140a2a7a7e9e965))
* scope worker log identity to async context ([4ced291](https://github.com/wen-templari/nanoflare/commit/4ced291db24180d353fa6b6693cf51ccfd9edcc5))

## [0.4.0](https://github.com/wen-templari/nanoflare/compare/v0.3.1...v0.4.0) (2026-08-09)


### Features

* generate typed service bindings ([43ba82e](https://github.com/wen-templari/nanoflare/commit/43ba82eeb918f63c263f349a0d7337b69125841a))
* update cli ([3bcbb7d](https://github.com/wen-templari/nanoflare/commit/3bcbb7d7c8a3d0ddf23ceec59e801e7ba46a1ad3))


### Bug Fixes

* add Vite plugin release recovery ([311d9da](https://github.com/wen-templari/nanoflare/commit/311d9da27c616a5d4af6ae527744d29665ac9c7c))

## [0.3.1](https://github.com/wen-templari/nanoflare/compare/v0.3.0...v0.3.1) (2026-08-08)


### Bug Fixes

* approve workerd build script ([a8c450c](https://github.com/wen-templari/nanoflare/commit/a8c450c8c337a471c741f75b1ec6e2bf8a145393))
* fix ci test ([238c49c](https://github.com/wen-templari/nanoflare/commit/238c49c46d286065d76a828af31786c0b99fa9e0))

## [0.3.0](https://github.com/wen-templari/nanoflare/compare/v0.2.3...v0.3.0) (2026-08-08)


### Features

* add Nanoflare starter templates ([59a81a7](https://github.com/wen-templari/nanoflare/commit/59a81a7b7706d4d69edb075b87d06bb816146a77))
* **vite-plugin:** add build support ([0b9cf72](https://github.com/wen-templari/nanoflare/commit/0b9cf72209a8a898759b2b7df4041665da4a466a))


### Bug Fixes

* derive compatibility fallback date at startup ([621b1bf](https://github.com/wen-templari/nanoflare/commit/621b1bf514c5daa8b9b73ffa9f9061e7da8e7258))
* keep create templates on current CLI ([212e729](https://github.com/wen-templari/nanoflare/commit/212e729cc1b81984008033f32ced4ea0cf06dccd))

## [0.2.3](https://github.com/wen-templari/nanoflare/compare/v0.2.2...v0.2.3) (2026-08-08)


### Bug Fixes

* simplify core release workflow ([82cecdc](https://github.com/wen-templari/nanoflare/commit/82cecdc350b828f6187914050194f1e95b44255a))

## [0.2.2](https://github.com/wen-templari/nanoflare/compare/v0.2.1...v0.2.2) (2026-08-08)


### Bug Fixes

* publish npm packages on core releases ([4e27ece](https://github.com/wen-templari/nanoflare/commit/4e27ece02d529465f5338ea20cc2d3c61c590b2e))

## [0.2.1](https://github.com/wen-templari/nanoflare/compare/v0.2.0...v0.2.1) (2026-08-08)


### Bug Fixes

* keep CLI platform dependencies lockfile-stable ([93566f4](https://github.com/wen-templari/nanoflare/commit/93566f41eadcec1c7764b59f430aea07e9cbc1b1))
* keep CLI platform dependencies lockfile-stable ([52be3f8](https://github.com/wen-templari/nanoflare/commit/52be3f8d4a65679a711b49ff70636c115a3e42d5))

## [0.2.0](https://github.com/wen-templari/nanoflare/compare/v0.1.6...v0.2.0) (2026-08-08)

### Features

- **gallery:** add local Vite worker development ([52222e7](https://github.com/wen-templari/nanoflare/commit/52222e7fad94c28b5fc579f196442f0037c8bde0))
- **gallery:** add local Vite worker development ([240c486](https://github.com/wen-templari/nanoflare/commit/240c4867e53ff6c613d78d4981da10d7814731c7))

### Bug Fixes

- add package repository metadata ([4578122](https://github.com/wen-templari/nanoflare/commit/45781222f5551b3d91674247e989520abd8a0166))

## [0.1.6](https://github.com/wen-templari/nanoflare/compare/v0.1.5...v0.1.6) (2026-08-08)

### Bug Fixes

- **vite-plugin:** set publish config to public access ([e0ffb81](https://github.com/wen-templari/nanoflare/commit/e0ffb81f40da01d5f081e8c5e38a218c51c66ec9))
