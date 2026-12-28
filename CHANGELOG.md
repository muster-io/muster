# Changelog

## [0.2.6](https://github.com/muster-io/muster/compare/v0.2.5...v0.2.6) (2026-12-28)


### Features

* **destinations:** keep one editable test reply per root and event ([#1069](https://github.com/muster-io/muster/issues/1069)) ([5b48c37](https://github.com/muster-io/muster/commit/5b48c374f9195e8cde94e07e6eea6885638e76dd))
* **destinations:** manually remove known test posts of the active editor session ([#1070](https://github.com/muster-io/muster/issues/1070)) ([87a8621](https://github.com/muster-io/muster/commit/87a8621f4c99474e3b8010771668660684d1d87c))
* **destinations:** mark test Destinations and bind confirmation to the actual target ([#1067](https://github.com/muster-io/muster/issues/1067)) ([df9571a](https://github.com/muster-io/muster/commit/df9571a683d68664c7f02cc0c516c3b290bf8115))
* **destinations:** preview examples, real Alert Groups and Alertmanager JSON ([#1064](https://github.com/muster-io/muster/issues/1064)) ([0676bdf](https://github.com/muster-io/muster/commit/0676bdf30ee2de5f7d8c5a72f20a17ca377556d1))
* **destinations:** send and update a marked test Root message in an editor session ([#1068](https://github.com/muster-io/muster/issues/1068)) ([331ef0c](https://github.com/muster-io/muster/commit/331ef0ca3dc4d80da656debe28561832c3fb2796))
* **messages:** activate profiles and reconcile existing Root messages ([#1056](https://github.com/muster-io/muster/issues/1056)) ([cd29e0f](https://github.com/muster-io/muster/commit/cd29e0f3c2e3ef0673ea0b05a3172ed986d720d3))
* **messages:** assign a Message profile to a Route and preserve the old REST view ([#1040](https://github.com/muster-io/muster/issues/1040)) ([f99f001](https://github.com/muster-io/muster/commit/f99f001eed8b77d7fc1220fd0ee9d35c8b4f6673))
* **messages:** bind Link rules to displayed values and Alerts ([#1049](https://github.com/muster-io/muster/issues/1049)) ([b60a83c](https://github.com/muster-io/muster/commit/b60a83c43944be042fb6cc4c14356e7a8325e61f))
* **messages:** compute Group Labels, Common Labels and annotations across the whole Alert Group ([#1045](https://github.com/muster-io/muster/issues/1045)) ([435a416](https://github.com/muster-io/muster/commit/435a416e33b03186680d160650a4dbbd8cc94eae))
* **messages:** confirm profile changes and bulk replacements atomically ([#1041](https://github.com/muster-io/muster/issues/1041)) ([8e5ec24](https://github.com/muster-io/muster/commit/8e5ec2434b999c9f21544c7d4062123340156877))
* **messages:** create independent profiles and choose the Organization defaults ([#1039](https://github.com/muster-io/muster/issues/1039)) ([fbea71a](https://github.com/muster-io/muster/commit/fbea71a6fc952466703578e6a64262e1d83bb2e9))
* **messages:** keep a protected minimum when blocks fail or a message is too long ([#1051](https://github.com/muster-io/muster/issues/1051)) ([a6fd089](https://github.com/muster-io/muster/commit/a6fd089ba8f1c5091817685dd1bcd9ff6795a3ac))
* **messages:** negotiate structured Bridge blocks and independent Thread editing ([#1055](https://github.com/muster-io/muster/issues/1055)) ([1fe6015](https://github.com/muster-io/muster/commit/1fe6015afebfb0ecae514d04e40cdc55f343fb37))
* **messages:** order and format the Alerts inside a message ([#1046](https://github.com/muster-io/muster/issues/1046)) ([10b9733](https://github.com/muster-io/muster/commit/10b97335ec7b982a4d614b5670e7c8b95ab8003c))
* **messages:** pin complete presentation at Alert Group creation ([#1043](https://github.com/muster-io/muster/issues/1043)) ([54c4a83](https://github.com/muster-io/muster/commit/54c4a83dcb8679747f64b98bcaa9600327d470ad))
* **messages:** preserve the recipients and order of legacy edits ([#1044](https://github.com/muster-io/muster/issues/1044)) ([fb0838a](https://github.com/muster-io/muster/commit/fb0838a4d2860c417454b8b836fd053132ee6683))
* **messages:** read the built-in Message profiles and their status styles ([#1036](https://github.com/muster-io/muster/issues/1036)) ([e60f46a](https://github.com/muster-io/muster/commit/e60f46a36d7ee391e51a84fd858af0cb1964908e))
* **messages:** render existing templates and track independent failures ([#1048](https://github.com/muster-io/muster/issues/1048)) ([8ff1789](https://github.com/muster-io/muster/commit/8ff1789072e5c55a01c8c5a486ef94eab0d1499f))
* **messages:** render Slack profile blocks and notification text ([#1054](https://github.com/muster-io/muster/issues/1054)) ([782dd75](https://github.com/muster-io/muster/commit/782dd75383ae7f5f939d668103c3b86c529af67a))
* **messages:** render Telegram profiles and address channel comments ([#1053](https://github.com/muster-io/muster/issues/1053)) ([3c91385](https://github.com/muster-io/muster/commit/3c91385cf00a969b11f9d1b1f0f81f22f0821056))
* **messages:** render the linked heading, independent text, time and service information ([#1047](https://github.com/muster-io/muster/issues/1047)) ([89d83e7](https://github.com/muster-io/muster/commit/89d83e7851be05ad5c16feb8f6d58fc8cf9f8028))
* **messages:** render Thread replies from the correct Alert episode ([#1050](https://github.com/muster-io/muster/issues/1050)) ([58f6cff](https://github.com/muster-io/muster/commit/58f6cff4264e05ea7646297c2de82f5c5b70b33a))
* **messages:** resolve four layers and preview an unsaved Message profile ([#1038](https://github.com/muster-io/muster/issues/1038)) ([a0bc99b](https://github.com/muster-io/muster/commit/a0bc99ba5a28f63f27221d47650561dd13c9c839))
* **messages:** send a C-38 test of a Message profile to Mattermost ([#1052](https://github.com/muster-io/muster/issues/1052)) ([096fee7](https://github.com/muster-io/muster/commit/096fee7dc01f504cc29e0c076bc2ca11530ca02a))
* **web:** configure block content, order, visibility and shortening ([#1059](https://github.com/muster-io/muster/issues/1059)) ([5f37555](https://github.com/muster-io/muster/commit/5f37555b3a542700925c8098756eedb48957ca4a))
* **web:** confirm assignment changes and incompatible Team ownership ([#1061](https://github.com/muster-io/muster/issues/1061)) ([b724113](https://github.com/muster-io/muster/commit/b724113501851f07a913f76431b0640fb371b449))
* **web:** control the preview source, mode and selected event ([#1065](https://github.com/muster-io/muster/issues/1065)) ([947cd6e](https://github.com/muster-io/muster/commit/947cd6e20e2d2d88c999d1bb9a4593f8c9f56f0e))
* **web:** edit structure beside a live Message profile preview ([#1058](https://github.com/muster-io/muster/issues/1058)) ([66a0ebf](https://github.com/muster-io/muster/commit/66a0ebf72d7443163d7575aed292baa9b6244fbc))
* **web:** inspect Bridge blocks and export sanitized payloads ([#1066](https://github.com/muster-io/muster/issues/1066)) ([f3d64d4](https://github.com/muster-io/muster/commit/f3d64d442d8149a3b8018f1aa13bb46147d5e649))
* **web:** manage editor tests and resume a restored tab ([#1071](https://github.com/muster-io/muster/issues/1071)) ([2c8737f](https://github.com/muster-io/muster/commit/2c8737f22b5d4168996693bbc7ac50fa90645e4b))
* **web:** open the Message profile catalogue and select an Organization default ([#1057](https://github.com/muster-io/muster/issues/1057)) ([eea3c00](https://github.com/muster-io/muster/commit/eea3c00c17b2e5df1278ff9e9f18d5f49ae17ec9))
* **web:** override channel and Route structure and transfer templates ([#1060](https://github.com/muster-io/muster/issues/1060)) ([7742e9c](https://github.com/muster-io/muster/commit/7742e9c46d427d65f7e35dc2d32262be1364f88f))


### Bug Fixes

* **messages:** align delivered profile details with previews and explain invalid edits ([#1063](https://github.com/muster-io/muster/issues/1063)) ([905ab81](https://github.com/muster-io/muster/commit/905ab81c0c8945d53e6865593e55bf32da974162))

## [0.2.5](https://github.com/muster-io/muster/compare/v0.2.4...v0.2.5) (2026-12-22)


### Bug Fixes

* **helm:** accept extraVolumeMounts and preserve the 0.2.4 alias ([#982](https://github.com/muster-io/muster/issues/982)) ([c8afb20](https://github.com/muster-io/muster/commit/c8afb20976676899e0911ad3ba6e30d36153541d))

## [0.2.4](https://github.com/muster-io/muster/compare/v0.2.3...v0.2.4) (2026-12-22)


### Features

* **accountlinks:** mark links that direct messages cannot reach and warn about them ([#973](https://github.com/muster-io/muster/issues/973)) ([966ce6e](https://github.com/muster-io/muster/commit/966ce6ebd1dc4128088f2605e9cf1ea8bf5f0b66))
* **bridge:** page people by direct message through bridges that declare it ([#972](https://github.com/muster-io/muster/issues/972)) ([254ec9f](https://github.com/muster-io/muster/commit/254ec9f26d8a1c318713914fe6170c20cd4440b3))
* **delivery:** send Pages by direct message in Mattermost and Slack ([#971](https://github.com/muster-io/muster/issues/971)) ([d768428](https://github.com/muster-io/muster/commit/d768428517b3105e2659e55fd0812d7be1597fbd))
* **delivery:** send Pages by direct message in Telegram ([#969](https://github.com/muster-io/muster/issues/969)) ([66a87aa](https://github.com/muster-io/muster/commit/66a87aa0a8e7f491b3307e4667b958022961609a))
* **delivery:** show an attached alert group as a line naming its main alert group in every messenger ([#960](https://github.com/muster-io/muster/issues/960)) ([d8f38a9](https://github.com/muster-io/muster/commit/d8f38a9462c5f5fc562f576e049044996918209b))
* **destinations:** add step-by-step test runs for bridge and outgoing webhook destinations ([#947](https://github.com/muster-io/muster/issues/947)) ([5afc74c](https://github.com/muster-io/muster/commit/5afc74c859e20591c0201797293c9ba65ffd6f37))
* **destinations:** add step-by-step test runs for telegram and slack destinations ([#946](https://github.com/muster-io/muster/issues/946)) ([d8e47e1](https://github.com/muster-io/muster/commit/d8e47e167020dfd8fbc23bff8a7d0f113069edbf))
* **destinations:** add step-by-step test runs of a destination with the people each step would mention ([#895](https://github.com/muster-io/muster/issues/895)) ([05f0c49](https://github.com/muster-io/muster/commit/05f0c4953faebc552065eec92b6a0fbd955ba92a))
* **destinations:** offer the chains a destination would page in and play them together on one timeline ([#954](https://github.com/muster-io/muster/issues/954)) ([fe1f9b3](https://github.com/muster-io/muster/commit/fe1f9b3dc1098941b72c56cd63f60a25d2b13429))
* **destinations:** record and answer presses on the test message of a step-by-step run ([#952](https://github.com/muster-io/muster/issues/952)) ([347b8ed](https://github.com/muster-io/muster/commit/347b8edc80446e37eba5b3ca61af14bb8a27fa4a))
* **escalation:** add the accelerated run of an escalation chain as a computation without effects ([#953](https://github.com/muster-io/muster/issues/953)) ([c9754cc](https://github.com/muster-io/muster/commit/c9754cc853ccb0c2bc668b8b3f6204b00d402981))
* **escalation:** queue Pages by direct message from Notification rules ([#968](https://github.com/muster-io/muster/issues/968)) ([5b11c60](https://github.com/muster-io/muster/commit/5b11c60019d7355b5766a2a7b6735706ef2d4006))
* **groups:** add the attach and detach commands for alert groups ([#929](https://github.com/muster-io/muster/issues/929)) ([7b9b399](https://github.com/muster-io/muster/commit/7b9b3991c757a79db094850398d1055d5b0c5a42))
* **groups:** filter the alert group list by attachment, attach in bulk and leave resolved-with alert groups out of the statistics ([#961](https://github.com/muster-io/muster/issues/961)) ([c661f27](https://github.com/muster-io/muster/commit/c661f27403698453ff29580da019c98f4f9a0b54))
* **groups:** let attached alert groups follow their main alert group and end the attachment on a resolve ([#958](https://github.com/muster-io/muster/issues/958)) ([3b61d8a](https://github.com/muster-io/muster/commit/3b61d8af6d549e9d5e54cbfeb89681f7495803fa))
* **groups:** stop the chains and timers of an attached alert group and start them over on detach ([#959](https://github.com/muster-io/muster/issues/959)) ([5293dcc](https://github.com/muster-io/muster/commit/5293dccd8d6ac53cdff33fb1a5773fa0daef433f))
* **helm:** support extra volumes and mounts for the server and migration container ([#980](https://github.com/muster-io/muster/issues/980)) ([7bf5979](https://github.com/muster-io/muster/commit/7bf5979092dab1a95281660349fcd8bf4974a1c2))
* **notificationrules:** add the direct message action and the Organization setting ([#967](https://github.com/muster-io/muster/issues/967)) ([0a84e11](https://github.com/muster-io/muster/commit/0a84e1199ba3ecd3212c3c8bfe57ce2d4664db1e))
* **telegram:** edit a direct message once and handle button presses ([#970](https://github.com/muster-io/muster/issues/970)) ([3c4afa6](https://github.com/muster-io/muster/commit/3c4afa6238ad553a45f2796ed59bad28bb0d496e))
* **web:** add attach and detach to the alert group page and list ([#962](https://github.com/muster-io/muster/issues/962)) ([335fdb9](https://github.com/muster-io/muster/commit/335fdb9b1b17d31ce08285f053120c21623f7751))
* **web:** add direct messages to the rule editors, profile and Alert handling ([#974](https://github.com/muster-io/muster/issues/974)) ([5f4cbcf](https://github.com/muster-io/muster/commit/5f4cbcfdc198f691c59cef1d3af2c79123de785d))
* **web:** add the escalation chains timeline to the destination test ([#956](https://github.com/muster-io/muster/issues/956)) ([eccf0f7](https://github.com/muster-io/muster/commit/eccf0f7a4aa12eef880deaa6a0630d4f3a1d1db1))
* **web:** add the step-by-step test of a destination with its steps and presses ([#955](https://github.com/muster-io/muster/issues/955)) ([fb7e3a4](https://github.com/muster-io/muster/commit/fb7e3a4d318bbd855179ebf15a679860747fe688))
* **web:** show direct message Pages on Alert Groups, Schedules, Routes and the dashboard ([#975](https://github.com/muster-io/muster/issues/975)) ([dcb3a97](https://github.com/muster-io/muster/commit/dcb3a97cc56997f834af0ebe22b595e52a504efc))


### Bug Fixes

* **delivery:** keep Bridge Attach and Detach replies on the current Root message ([#979](https://github.com/muster-io/muster/issues/979)) ([6c8bfcd](https://github.com/muster-io/muster/commit/6c8bfcd41990d03696c5b2d13e8e50ffa2cb511a))


### Dependencies

* **deps:** update go toolchain directive to v1.27.5 ([#949](https://github.com/muster-io/muster/issues/949)) ([6eb355a](https://github.com/muster-io/muster/commit/6eb355adcda571934966abe11781947aeb14cb22))

## [0.2.3](https://github.com/muster-io/muster/compare/v0.2.2...v0.2.3) (2026-12-09)


### Features

* **delivery:** hold back the messages of kept-back alert groups and mark their root messages ([#922](https://github.com/muster-io/muster/issues/922)) ([c43c29d](https://github.com/muster-io/muster/commit/c43c29dc7898cc5e7e222726dd3d899e0b6522e7))
* **delivery:** publish alert groups with a mark when no maintenance window keeps them back ([#923](https://github.com/muster-io/muster/issues/923)) ([480297c](https://github.com/muster-io/muster/commit/480297ca152b1cf8b7edc1ff3adafe80bf68def7))
* **escalation:** stop escalation chains and timers of kept-back alert groups and start them over at the end of a window ([#924](https://github.com/muster-io/muster/issues/924)) ([0a4bbca](https://github.com/muster-io/muster/commit/0a4bbcaea5150b698e1632053ae900b6d86d337a))
* **maintenance:** add maintenance windows with their api, permissions and audit log ([#868](https://github.com/muster-io/muster/issues/868)) ([9ff98ab](https://github.com/muster-io/muster/commit/9ff98ab96fd334889bf85705d93d29ebdb9be97a))
* **maintenance:** keep back and release the alert groups of a window at its start and end in batches ([#921](https://github.com/muster-io/muster/issues/921)) ([67f5dd1](https://github.com/muster-io/muster/commit/67f5dd1ae5cbc27e8800ca13304d306050123db2))
* **maintenance:** keep back the alert groups a window covers and record it on them ([#920](https://github.com/muster-io/muster/issues/920)) ([7a1b5de](https://github.com/muster-io/muster/commit/7a1b5de1ae48f7031e2cdb0e0b58f63a20c7c0f6))
* **maintenance:** start and end maintenance windows on any replica and close them with their object ([#917](https://github.com/muster-io/muster/issues/917)) ([6b1528e](https://github.com/muster-io/muster/commit/6b1528e99d06e5145028be9ce9a60f65e74deb3b))
* **web:** add maintenance windows to the integration, route and team pages and a list of windows ([#925](https://github.com/muster-io/muster/issues/925)) ([69b76fa](https://github.com/muster-io/muster/commit/69b76faf3eead076a8bb8a59386f21d6874261db))
* **web:** show kept-back alert groups on their page, list and timeline ([#926](https://github.com/muster-io/muster/issues/926)) ([06d59cb](https://github.com/muster-io/muster/commit/06d59cb6a6d2e0e723a56513512fa445d832f420))

## [0.2.2](https://github.com/muster-io/muster/compare/v0.2.1...v0.2.2) (2026-12-08)


### Features

* **bridge:** add the order of the message blocks to the layout of the bridge protocol ([#910](https://github.com/muster-io/muster/issues/910)) ([9d1bd54](https://github.com/muster-io/muster/commit/9d1bd5416959a928d614ca1bb09bea99730dc69e))
* **destinations:** send a test message with the route's layout or an unsaved one from any alert group ([#912](https://github.com/muster-io/muster/issues/912)) ([16c8c3b](https://github.com/muster-io/muster/commit/16c8c3b3884ca36c9f04d425be6f26f347db8b4c))
* **groups:** add statistics of the people paged and the load-test data of the dashboard ([#902](https://github.com/muster-io/muster/issues/902)) ([41af772](https://github.com/muster-io/muster/commit/41af7722d9c78b36506e9e6cbda87b8f38fa0975))
* **groups:** add statistics of the whole selection with the critical split and of noisy alert titles ([#882](https://github.com/muster-io/muster/issues/882)) ([931f8da](https://github.com/muster-io/muster/commit/931f8dad089ed60ee4f6891c2df8e89053f245d3))
* **messages:** lay out root messages by the message layout of the route in every messenger ([#909](https://github.com/muster-io/muster/issues/909)) ([fe19bb4](https://github.com/muster-io/muster/commit/fe19bb47e7f1ded363c5a25e0d4f119caa1a360b))
* **messages:** preview an unsaved message layout with the payload of each messenger ([#911](https://github.com/muster-io/muster/issues/911)) ([96c4e29](https://github.com/muster-io/muster/commit/96c4e291d5de231756fb11afc92d095bc7ee06b0))
* **metrics:** observe the delivery latency in finer buckets around the 5 s objective ([#903](https://github.com/muster-io/muster/issues/903)) ([2d3b98f](https://github.com/muster-io/muster/commit/2d3b98f9fd83f14bea52f8a4d4e559dda067f070))
* **routing:** add the message layout of a route with its checks and the re-render of open messages ([#884](https://github.com/muster-io/muster/issues/884)) ([54c2deb](https://github.com/muster-io/muster/commit/54c2deb50b103347a05561925e4cfe11806a909b))
* **web:** add the dashboard section with the figures and the chart per day to the home page ([#905](https://github.com/muster-io/muster/issues/905)) ([88c86c7](https://github.com/muster-io/muster/commit/88c86c7c38d933b5f321630db113e36fae09ccab))
* **web:** add the message layout editor of a route with its blocks and fields ([#913](https://github.com/muster-io/muster/issues/913)) ([d7915dd](https://github.com/muster-io/muster/commit/d7915dda92fbdef85a432c36000fcbdf281bb652))
* **web:** add the tables of who was paged and of noisy alerts to the dashboard ([#907](https://github.com/muster-io/muster/issues/907)) ([aa84723](https://github.com/muster-io/muster/commit/aa84723bb0796f0043574350e386fd6d400024ee))
* **web:** preview the message layout on real alert groups in each messenger ([#914](https://github.com/muster-io/muster/issues/914)) ([58a69ff](https://github.com/muster-io/muster/commit/58a69ffc90b2ddd73bd87a716481524bd9e94aa5))

## [0.2.1](https://github.com/muster-io/muster/compare/v0.2.0...v0.2.1) (2026-12-01)


### Features

* **escalation:** carry the condition of each run step and the destination types of each page ([#765](https://github.com/muster-io/muster/issues/765)) ([7ef50e8](https://github.com/muster-io/muster/commit/7ef50e85311028b80b063b8829a9c8ccaf6f8457))
* **escalation:** carry the outcome of each person a page names in the runs of a chain ([#755](https://github.com/muster-io/muster/issues/755)) ([807caff](https://github.com/muster-io/muster/commit/807caffadb945e70ee1abe905d4ea58d7323bc35))
* **escalation:** record on each page whether it was made outside working hours ([#869](https://github.com/muster-io/muster/issues/869)) ([876a280](https://github.com/muster-io/muster/commit/876a280fbb53d23026fce116f3289abc4db5b01f))
* **gateways:** measure how long a call waits for its first attempt ([#775](https://github.com/muster-io/muster/issues/775)) ([69ea991](https://github.com/muster-io/muster/commit/69ea991b10b2ca1bbd236f39c898e5e9f18133c9))
* **groups:** let new alerts remove the acknowledgement of an alert group where the route says so ([#876](https://github.com/muster-io/muster/issues/876)) ([5cee972](https://github.com/muster-io/muster/commit/5cee9727d868cc954cdfeb43df5ab47439528472))
* **groups:** record the rows a route's loud events govern as quiet when the route does not list them ([#874](https://github.com/muster-io/muster/issues/874)) ([3e8e865](https://github.com/muster-io/muster/commit/3e8e865ebd0295b08c44b5fcdd7ca43ed7a9a45b))
* **routing:** add the loud events and the removal of an acknowledgement by new alerts to the route policy ([#862](https://github.com/muster-io/muster/issues/862)) ([2be0a85](https://github.com/muster-io/muster/commit/2be0a85898042bdfba4eea8e20c59e0a658f2c74))
* **users:** add the theme to the profile of a person ([#863](https://github.com/muster-io/muster/issues/863)) ([e02e0ff](https://github.com/muster-io/muster/commit/e02e0ffcb1a8d52c71a4d497d117570b22a64acc))
* **web:** add the editor of whole notification rule sequences to the profile ([#865](https://github.com/muster-io/muster/issues/865)) ([07615ea](https://github.com/muster-io/muster/commit/07615eae778396d88447b4233f202109bdf62619))
* **web:** add the loud and quiet section to the route form ([#880](https://github.com/muster-io/muster/issues/880)) ([a95bf9c](https://github.com/muster-io/muster/commit/a95bf9cdcc47b1e578889d20e54b476d0e6c8b8b))
* **web:** add the notification rules editor to a user's page and the organization's alert handling ([#871](https://github.com/muster-io/muster/issues/871)) ([5ae6282](https://github.com/muster-io/muster/commit/5ae6282ff392f5450a2e8aaf2a8b0eadef7a99f5))
* **web:** add the theme switch to the profile and the user menu, applied before the first paint ([#878](https://github.com/muster-io/muster/issues/878)) ([fed4b99](https://github.com/muster-io/muster/commit/fed4b99880b62d70a67992ecae64a3bfe3a3f37c))
* **webhooks:** carry the token of an everyone mention in events ([#758](https://github.com/muster-io/muster/issues/758)) ([82c4480](https://github.com/muster-io/muster/commit/82c4480b8bf9575f6009d493ce03e1bf902e2237))


### Bug Fixes

* **escalation:** keep the destination types of a page after its thread replies are pruned ([#795](https://github.com/muster-io/muster/issues/795)) ([582aae2](https://github.com/muster-io/muster/commit/582aae21b801e455bb97f8264e7ccc83a8367ea9))
* **retention:** choose the batch of each prune statement once ([#756](https://github.com/muster-io/muster/issues/756)) ([560e8cd](https://github.com/muster-io/muster/commit/560e8cd96644643346f5e60eb38f8c759623c1d3))


### Performance Improvements

* **delivery:** claim past the due work of broken destinations at the front of the due range ([#870](https://github.com/muster-io/muster/issues/870)) ([651a86a](https://github.com/muster-io/muster/commit/651a86a81db82964bd1bd9979451a46cc008b611))
* **delivery:** read the next due work of each destination through its pending index ([#866](https://github.com/muster-io/muster/issues/866)) ([97118be](https://github.com/muster-io/muster/commit/97118be7973bbf55492f4b073ff7aedf86cecaf2))
* **delivery:** skip the claims whose skip lists leave no destination with due work ([#778](https://github.com/muster-io/muster/issues/778)) ([df97964](https://github.com/muster-io/muster/commit/df97964c12619628bc39260803307e614086b08f))

## [0.2.0](https://github.com/muster-io/muster/compare/v0.1.4...v0.2.0) (2026-11-29)


### ⚠ BREAKING CHANGES

* Read the upgrade notes of 0.2.0 before you upgrade from 0.1.x, and take a database backup first: https://muster-io.github.io/muster/0.2/install/versions/#upgrade-notes. In short:
    - Migrations 0021 to 0057 apply when the first 0.2.0 replica starts. Upgrade at a quiet time: some take locks on busy tables and can fail on a lock timeout or a deadlock with the running replicas, which leaves the schema dirty (the notes give the recovery), and 0052 to 0055 build indexes inside a transaction, so writes to `alert_groups`, `deliveries` and `thread_replies` wait while they build. A 0.1 replica that restarts afterwards exits with `schema_too_new`: finish the rollout promptly, and change no configuration, nor rely on Pages, Assignees or calls through Notification gateways, until every replica runs 0.2.0.
    - 0.1.4 and earlier can crash-loop on a Route with a line template, when a timer re-renders the Root message of an Alert Group with no Alerts to list, such as at the end of a Grace period. 0.2.0 fixes it; until you upgrade, remove the line template from such Routes.
    - Marking a Route urgent and the Organization's "critical is Urgent" stop acting: an Alert Group is Urgent exactly when its Severity level is critical, and the Routes marked urgent get the Minimum severity critical. An Organization that had turned "critical is Urgent" off now has Urgent critical Alert Groups. A client that sends `urgent` or `critical_is_urgent` keeps working, and reads keep both until 0.3.0.
    - The Route profile id `on_call` is now `paging`: a client that types the enum of `listRouteProfiles` or looks up `on_call` must use `paging`.
    - A Role mapping entry that ends in `/*` is a subtree: `platform/*`, which matched only that exact group name on 0.1, now matches `platform` and every group below it, so review such entries before the upgrade. Saving the OIDC settings with `*` anywhere else in an entry is refused with `422`.
    - The Helm chart prefixes an `image.repository` without a registry host with `ghcr.io`, and a `global.imageRegistry` from an umbrella chart now applies to Muster: to keep pulling `myorg/muster` from Docker Hub, set `image.registry` to `docker.io` or write the full path; a local image for kind or minikube needs an empty `image.registry`.
    - A Bridge push secret must have at least 24 bytes: saving a shorter one is refused with `422` `invalid_format`. One saved on 0.1 keeps working and is warned about (`push_secret_too_short`, `muster doctor`); replace it in Muster and in the bridge.
    - A compose file kept from 0.1 needs the PostgreSQL limits of the new compose example, `mem_limit: 768m` (up from `160m`) and `maintenance_work_mem=32MB`, or the kernel may kill PostgreSQL for memory.
    - Without an error: Mattermost buttons posted on 0.1 are refreshed at their first press, which changes nothing; the Route "Muster internal alerts" should also group by `schedule` and `connection`; Team mentions in Slack need the scope `usergroups:read`; with no Teams, Alerts with the label `team` record `unknown_team_value`, also as events of outgoing webhooks in events mode; three alert rules of the chart are new and on by default; retention now removes the deliveries of Alert Groups resolved past `retention.alert_details`; and the Terraform provider needs Muster 0.2.0 or newer.

### Features

* **api:** list the pages of escalation chain runs and timeline entries ([#633](https://github.com/muster-io/muster/issues/633)) ([0fa1ba9](https://github.com/muster-io/muster/commit/0fa1ba967028c529e512807cf1685b673d27e910))
* **api:** mark connections, destinations and settings managed by a tool ([#725](https://github.com/muster-io/muster/issues/725)) ([8dac7d0](https://github.com/muster-io/muster/commit/8dac7d07fecba8c4afaa6e800fcef5767e5e5bbc))
* **api:** publish the specification under MIT and mark configuration managed by a tool ([#719](https://github.com/muster-io/muster/issues/719)) ([04718b9](https://github.com/muster-io/muster/commit/04718b93315542dd158c2362e4e08f2070ad353f))
* **bridge:** add the gateway role with sendNotification and notification_acknowledged ([#518](https://github.com/muster-io/muster/issues/518)) ([c0f4b99](https://github.com/muster-io/muster/commit/c0f4b99df4b7ab8ad052223ff823de5df475befa))
* **bridge:** send the structured message layout to bridges ([#512](https://github.com/muster-io/muster/issues/512)) ([95a3556](https://github.com/muster-io/muster/commit/95a3556872a4a6ddc166e28ab080e3e30d10a791))
* **chart:** add a Paging row to the dashboard ([#666](https://github.com/muster-io/muster/issues/666)) ([fa27454](https://github.com/muster-io/muster/commit/fa27454c5df0f766e857ad5f6e2c938dfc00afda))
* **delivery:** record undelivered mentions and warn about them on the destination ([#590](https://github.com/muster-io/muster/issues/590)) ([8ad5886](https://github.com/muster-io/muster/commit/8ad58860a369fb0084a63d51c2307fb8ce0fc7fc))
* **destinations:** choose the buttons of root messages per organization and destination ([#478](https://github.com/muster-io/muster/issues/478)) ([8c8d180](https://github.com/muster-io/muster/commit/8c8d1803fc7541a43d3fec4b0fb699f80ae93558))
* **doctor:** check the schema version against the binary's migrations ([#717](https://github.com/muster-io/muster/issues/717)) ([0dd77b7](https://github.com/muster-io/muster/commit/0dd77b78d9690586fbf3278557dfb50e13b6d7ec))
* **escalation:** add escalation chains with their steps and name them on routes and teams ([#578](https://github.com/muster-io/muster/issues/578)) ([709ed04](https://github.com/muster-io/muster/commit/709ed0471d5818b9e31040c8d616fb41560986c6))
* **escalation:** page people by mention in the threads of their chains ([#602](https://github.com/muster-io/muster/issues/602)) ([b97398e](https://github.com/muster-io/muster/commit/b97398e9c95ad5d6c64b47d4d8d427ba9a00ff1c))
* **escalation:** page people in telegram, through bridges and to outgoing webhooks ([#614](https://github.com/muster-io/muster/issues/614)) ([a4d5f17](https://github.com/muster-io/muster/commit/a4d5f17ae8b9ed8a01feca58445d482fc85fc906))
* **escalation:** page people through notification gateways from steps and rules ([#637](https://github.com/muster-io/muster/issues/637)) ([08cee2d](https://github.com/muster-io/muster/commit/08cee2d34a1c1b85b226faa97e07a3fc9e172aba))
* **escalation:** run escalation chains on alert groups with the ack timeout and unclaimed ([#585](https://github.com/muster-io/muster/issues/585)) ([e16667f](https://github.com/muster-io/muster/commit/e16667fc4a832c78b7db2a524255eecd8d011e5f))
* **escalation:** send escalation_webhook from a step to its outgoing webhook ([#589](https://github.com/muster-io/muster/issues/589)) ([4274835](https://github.com/muster-io/muster/commit/4274835642c45b93efdc1bc7281e74562460cd03))
* **gateways:** acknowledge alert groups from a call through a notification gateway ([#521](https://github.com/muster-io/muster/issues/521)) ([d388cf2](https://github.com/muster-io/muster/commit/d388cf21a271c3d15913ae50cdfead4eec822135))
* **gateways:** confirm contacts at notification gateways with a code ([#519](https://github.com/muster-io/muster/issues/519)) ([a05bdcc](https://github.com/muster-io/muster/commit/a05bdcc1606ae8c3a70ec2252681314b64cef464))
* **gateways:** mark failing notification gateways broken and alert about them ([#525](https://github.com/muster-io/muster/issues/525)) ([c5326ea](https://github.com/muster-io/muster/commit/c5326ea4efc968e2eef39ec3336e01e380d541c5))
* **gateways:** queue calls through notification gateways with combining and retries ([#520](https://github.com/muster-io/muster/issues/520)) ([f7b72d2](https://github.com/muster-io/muster/commit/f7b72d2d6639e0cdf98814c4904b2fe537442e86))
* **groups:** track the assignees that escalation chains page and show them in messages ([#618](https://github.com/muster-io/muster/issues/618)) ([8d0500a](https://github.com/muster-io/muster/commit/8d0500ace1b9f1956269f6a70c56981eeff4c7e0))
* **helm:** set annotations per ingress and the image registry as its own key ([#481](https://github.com/muster-io/muster/issues/481)) ([4b1bc34](https://github.com/muster-io/muster/commit/4b1bc34bd976005d2bc5893fd32016ba33ce8779))
* **mentions:** mention people, groups, teams and on-calls through entries per loud event ([#572](https://github.com/muster-io/muster/issues/572)) ([f64cb76](https://github.com/muster-io/muster/commit/f64cb76c8099e423814d77f0f11fc833048f13a0))
* **mentions:** write group mentions in slack, and group and everyone mentions through bridges ([#583](https://github.com/muster-io/muster/issues/583)) ([b99476d](https://github.com/muster-io/muster/commit/b99476da7eaa0f51e400b2426d02d6f1dec7bf55))
* **messages:** lay out root messages compactly with labels chosen per route ([#497](https://github.com/muster-io/muster/issues/497)) ([cedc853](https://github.com/muster-io/muster/commit/cedc853f412218b2a441dbcdadc3a7e29f33bb11))
* **notificationrules:** add personal notification rules with organization defaults ([#531](https://github.com/muster-io/muster/issues/531)) ([1a52d99](https://github.com/muster-io/muster/commit/1a52d990ddf585e85844f3b8256a81363b63e039))
* **oidc:** read each mapping entry from its own claim and sync team membership from the identity provider ([#488](https://github.com/muster-io/muster/issues/488)) ([9c85c5d](https://github.com/muster-io/muster/commit/9c85c5d8a548fe14bed8eef148b85c425525684b))
* **routing:** deliver to the teams of an alert group with severity conditions per destination ([#507](https://github.com/muster-io/muster/issues/507)) ([abc127b](https://github.com/muster-io/muster/commit/abc127b090a97ca0389622bdf1ed55234cc353fb))
* **routing:** preview where a route's alerts go ([#509](https://github.com/muster-io/muster/issues/509)) ([3747720](https://github.com/muster-io/muster/commit/374772060b7610c05b01179396920665111a1f97))
* **routing:** publish quietly and give final edits when route and team destinations change ([#508](https://github.com/muster-io/muster/issues/508)) ([56b2f0e](https://github.com/muster-io/muster/commit/56b2f0e3834ea8fdf68ecf7ee15dd7ed7a4b936c))
* **routing:** rename the route profile on-call to paging ([#477](https://github.com/muster-io/muster/issues/477)) ([9ec5a31](https://github.com/muster-io/muster/commit/9ec5a31f649d39c02fca72c3b31b72b6979662c8))
* **routing:** replace the urgent mark with a minimum severity on routes ([#474](https://github.com/muster-io/muster/issues/474)) ([1c80616](https://github.com/muster-io/muster/commit/1c8061639df5537f4c9386b397da5fe50d1e16e4))
* **schedules:** add a personal ical feed of on-call times ([#496](https://github.com/muster-io/muster/issues/496)) ([4c1579a](https://github.com/muster-io/muster/commit/4c1579afef80d5c97103fd0d1ca5ebf437166dee))
* **schedules:** add schedules with rotation layers, overrides and the on-call ([#489](https://github.com/muster-io/muster/issues/489)) ([74c3409](https://github.com/muster-io/muster/commit/74c3409fb401d500cb9266ec20500951977a9753))
* **schedules:** let an admin revoke a user iCal feed and count feed fetches ([#537](https://github.com/muster-io/muster/issues/537)) ([1eef3aa](https://github.com/muster-io/muster/commit/1eef3aa5fef491822f3f71d110d7f270c4a0f233))
* **schedules:** report gaps of schedules with an internal alert and show who is on call now ([#498](https://github.com/muster-io/muster/issues/498)) ([006654a](https://github.com/muster-io/muster/commit/006654aaea694ae0aa25ab6dc8dfb4f9f0e8b046))
* **schedules:** warn about on-calls whom the destinations of their chains cannot mention ([#624](https://github.com/muster-io/muster/issues/624)) ([82b6175](https://github.com/muster-io/muster/commit/82b61752b7b0aa44ec79996647e8e4ebf0470af0))
* **schedules:** warn about on-calls whom the team's destinations cannot mention ([#570](https://github.com/muster-io/muster/issues/570)) ([9191e7e](https://github.com/muster-io/muster/commit/9191e7e93c1928a532e8b723c22452c7e771a2cf))
* **statistics:** record who acknowledged first and add statistics by team and by people ([#579](https://github.com/muster-io/muster/issues/579)) ([2336ca0](https://github.com/muster-io/muster/commit/2336ca0df5243710c0e7a9eca7e75d160c0ed2f6))
* **teams:** add team mentions per connection with the groups each connection can read ([#561](https://github.com/muster-io/muster/issues/561)) ([1479631](https://github.com/muster-io/muster/commit/147963158fc4d75a78780f0cace99fea68d6c2a0))
* **teams:** add teams with people, owners and working hours ([#476](https://github.com/muster-io/muster/issues/476)) ([175e700](https://github.com/muster-io/muster/commit/175e700815cf0f8e0b042d086d40117b0b5f6cf5))
* **teams:** give alerts and alert groups their teams from the team label and team matchers ([#487](https://github.com/muster-io/muster/issues/487)) ([7e77391](https://github.com/muster-io/muster/commit/7e77391461c45f1e05d95314d81cd5ad3b19ea78))
* **teams:** list unknown team label values and evaluate open alert groups on save ([#495](https://github.com/muster-io/muster/issues/495)) ([9eb00a3](https://github.com/muster-io/muster/commit/9eb00a3f02a78406dd521f5b90dd4d7ff89c176c))
* **web:** add the schedule page with its two-week view and overrides ([#582](https://github.com/muster-io/muster/issues/582)) ([7411bf3](https://github.com/muster-io/muster/commit/7411bf378f44765efbdd765e462ce03c92e517e0))
* **web:** add the teams pages and the owning team of routes and destinations ([#514](https://github.com/muster-io/muster/issues/514)) ([34ff9c5](https://github.com/muster-io/muster/commit/34ff9c5bd131579b194b989b84e658428e6b308e))
* **web:** build escalation chains and name them on routes and teams ([#644](https://github.com/muster-io/muster/issues/644)) ([559f574](https://github.com/muster-io/muster/commit/559f5741dfb030529f3901f52462d82ded4b1c27))
* **web:** choose the buttons of root messages on the destination form and the organization page ([#485](https://github.com/muster-io/muster/issues/485)) ([e8c2510](https://github.com/muster-io/muster/commit/e8c2510c278c525a49285b630c6ddaa791f91df9))
* **web:** choose the labels of root messages and preview the layout per messenger ([#517](https://github.com/muster-io/muster/issues/517)) ([84a6deb](https://github.com/muster-io/muster/commit/84a6deb5217895ea5a7a193124dd50746260dd49))
* **web:** choose the minimum severity on the route form ([#482](https://github.com/muster-io/muster/issues/482)) ([65639ee](https://github.com/muster-io/muster/commit/65639ee4361c7c7328363b4f5998e77e47894730))
* **web:** confirm a contact for calls and show notification gateways ([#595](https://github.com/muster-io/muster/issues/595)) ([aa38933](https://github.com/muster-io/muster/commit/aa38933351e6f45d58fcd762a139f6fd180d9d1a))
* **web:** edit mention entries per loud event and how each team is mentioned ([#596](https://github.com/muster-io/muster/issues/596)) ([2bad900](https://github.com/muster-io/muster/commit/2bad90070473b18740c43bce4a968f8b662ed842))
* **web:** route to the teams from the label with severity conditions and a delivery preview ([#516](https://github.com/muster-io/muster/issues/516)) ([12a60a7](https://github.com/muster-io/muster/commit/12a60a72ab90b2024ad3c20d18a6461baf68d79f))
* **web:** show and switch notification rules in the profile and the organization ([#597](https://github.com/muster-io/muster/issues/597)) ([ee4c406](https://github.com/muster-io/muster/commit/ee4c4060e4068eee1ee5167418f103cee6cee6a5))
* **web:** show running escalation chains and assignees and list what pages me ([#646](https://github.com/muster-io/muster/issues/646)) ([d252acf](https://github.com/muster-io/muster/commit/d252acfd2145f885b97ecd76f50a7975a0a00265))
* **web:** show statistics by team and by people with the filters of the alert group list ([#580](https://github.com/muster-io/muster/issues/580)) ([7d74ff9](https://github.com/muster-io/muster/commit/7d74ff9fe452aa479de1440f3d6c86380d8ec239))
* **web:** show the teams of alerts and alert groups and the unknown team label values ([#515](https://github.com/muster-io/muster/issues/515)) ([127c6b0](https://github.com/muster-io/muster/commit/127c6b0ab11dd61bfe82708ff24d901e7aeaff15))
* **web:** show which tool manages a configuration object and warn before changes ([#727](https://github.com/muster-io/muster/issues/727)) ([986cd2f](https://github.com/muster-io/muster/commit/986cd2fba26f405e10e77236e964be25e80c19f4))
* **web:** show who is on call now and the ical link ([#584](https://github.com/muster-io/muster/issues/584)) ([efd6b3c](https://github.com/muster-io/muster/commit/efd6b3c18ffa5d2e3f3de08f3c9fd22f4ea41e65))


### Bug Fixes

* **accountlinks:** count link code requests per User and cap an account's codes across Users ([#688](https://github.com/muster-io/muster/issues/688)) ([668f5fb](https://github.com/muster-io/muster/commit/668f5fba3fabb69d0e456f7b76fbcdc82ee4b0df))
* **api:** save a mark-only change without the destination check or a connection restart ([#740](https://github.com/muster-io/muster/issues/740)) ([0c77c3d](https://github.com/muster-io/muster/commit/0c77c3d7a50f6de2b713aa04148dcb41b1e0083b))
* **bridge:** do not count people named without a mention marker as reached ([#654](https://github.com/muster-io/muster/issues/654)) ([8aeeca0](https://github.com/muster-io/muster/commit/8aeeca04ca898c07a0bc59b526eab02314d32147))
* **bridge:** read the bridge's info when a bridge connection is saved ([#682](https://github.com/muster-io/muster/issues/682)) ([b925693](https://github.com/muster-io/muster/commit/b925693ea81125ab6a684fb53a5119b175d9a618))
* **bridge:** record a mention left out for length as not delivered ([#621](https://github.com/muster-io/muster/issues/621)) ([c4b372f](https://github.com/muster-io/muster/commit/c4b372fcee7f6e8f8b7bd61f05854b60d8f96298))
* **bridge:** record group, team and everyone mentions left out for length as not delivered ([#676](https://github.com/muster-io/muster/issues/676)) ([a52664e](https://github.com/muster-io/muster/commit/a52664e43cec7a3cba59d4c48c036be0fad0ba95))
* **bridge:** require push secrets of at least 24 bytes and warn about shorter stored ones ([#686](https://github.com/muster-io/muster/issues/686)) ([c687d71](https://github.com/muster-io/muster/commit/c687d7168cae615c1e46962e5a9bf028c11226d8))
* **bridge:** turn a template's group mention token into a group mention ([#639](https://github.com/muster-io/muster/issues/639)) ([f1a9ae4](https://github.com/muster-io/muster/commit/f1a9ae46b0fbb216ff091f4ca5ee4342a9623482))
* **bridge:** turn template here, channel and all tokens into mentions a bridge declares ([#622](https://github.com/muster-io/muster/issues/622)) ([9af0bca](https://github.com/muster-io/muster/commit/9af0bca2787feb453e9fc3d073ba447ac286c80e))
* **compose:** give PostgreSQL room for about 100,000 Alert Groups ([#722](https://github.com/muster-io/muster/issues/722)) ([d47d80f](https://github.com/muster-io/muster/commit/d47d80ff20f3d38b21c6927b348c3a2d85e141ea))
* **connections:** limit a telegram destination check by its connection alone ([#615](https://github.com/muster-io/muster/issues/615)) ([602dbdc](https://github.com/muster-io/muster/commit/602dbdc39ac13e8709afc3b644ebdca043bdf952))
* **connections:** limit mattermost, slack and bridge destination checks by their connection alone ([#635](https://github.com/muster-io/muster/issues/635)) ([3619dee](https://github.com/muster-io/muster/commit/3619dee3776baa8584e563eaf73df86433d70ef8))
* **db:** retry a migration transaction that ends on a deadlock or lock timeout ([#611](https://github.com/muster-io/muster/issues/611)) ([55560dc](https://github.com/muster-io/muster/commit/55560dc922609c652202c84deb0fa355dae54139))
* **delivery:** bound alert edits, thread replies and webhook events to the rows due at round start and skip destinations whose limiter refused ([#544](https://github.com/muster-io/muster/issues/544)) ([4bec38e](https://github.com/muster-io/muster/commit/4bec38e4230addb3bab9efac3999286376a7bbd7))
* **delivery:** bound urgent claims to the rows due at the start of each visit and skip destinations refused in it ([#553](https://github.com/muster-io/muster/issues/553)) ([453a96d](https://github.com/muster-io/muster/commit/453a96d48c4b75a495faf88dc724120add1f4d13))
* **delivery:** carry refused destination and connection limiters across rounds, sleep until their token and wake on limiter changes ([#559](https://github.com/muster-io/muster/issues/559)) ([e4d0201](https://github.com/muster-io/muster/commit/e4d02014131d73c6f49d73ec1a4d4e0a64df1ba8))
* **delivery:** claim configuration edits after publications and alert edits ([#533](https://github.com/muster-io/muster/issues/533)) ([6055459](https://github.com/muster-io/muster/commit/60554597eb9c469cf5bb7cbcbd02dedd774ef3e2))
* **delivery:** claim thread replies ahead of configuration edits ([#539](https://github.com/muster-io/muster/issues/539)) ([654abbd](https://github.com/muster-io/muster/commit/654abbdd43fc4fd52d80eb832bd3e414388b43b1))
* **delivery:** keep the transient retry backoff of a pending delivery when its desired state changes ([#638](https://github.com/muster-io/muster/issues/638)) ([8193eb2](https://github.com/muster-io/muster/commit/8193eb2c304544d0514e47e9db5231c846a36b92))
* **delivery:** keep the transient retry backoff when a delivery is retired or rejoins ([#649](https://github.com/muster-io/muster/issues/649)) ([471d4b6](https://github.com/muster-io/muster/commit/471d4b6372051651edf38655126b1844c753731c))
* **delivery:** lock deleted destinations in id order when wiping their secrets ([#634](https://github.com/muster-io/muster/issues/634)) ([7c15948](https://github.com/muster-io/muster/commit/7c1594819abc0c985b401e8ac97420076397fd0d))
* **delivery:** remove the deliveries of alert groups resolved past the details retention ([#689](https://github.com/muster-io/muster/issues/689)) ([1230b8c](https://github.com/muster-io/muster/commit/1230b8ca9a7b5516889fde0fc1a5c5c50f20b373))
* **delivery:** settle a page whose root message ends not delivered ([#619](https://github.com/muster-io/muster/issues/619)) ([e9b0f6f](https://github.com/muster-io/muster/commit/e9b0f6fde8d2c4fbcc7a89c2950bc669355cfa83))
* **delivery:** start a revived delivery with a fresh transient budget ([#653](https://github.com/muster-io/muster/issues/653)) ([d42e298](https://github.com/muster-io/muster/commit/d42e2989a657de000f35de02738d7131cbde4b3f))
* **doctor:** read the outbound address policy once per organization before the checks ([#505](https://github.com/muster-io/muster/issues/505)) ([6c0ec22](https://github.com/muster-io/muster/commit/6c0ec22f4e04880fb2e56860d9d80324647d21e7))
* **escalation:** page each person once when a chain run's timer fires late ([#620](https://github.com/muster-io/muster/issues/620)) ([98267a4](https://github.com/muster-io/muster/commit/98267a4dfb94ceeb315f1ad4f0dcb2bbbe7af41e))
* **gateways:** bind a gateway acknowledgement to its call's notification and to a recent call ([#684](https://github.com/muster-io/muster/issues/684)) ([25135f6](https://github.com/muster-io/muster/commit/25135f6083e63ee06ede72c9d50392a6b02c2542))
* **gateways:** count contact code requests per User and cap codes across Users without revealing it ([#681](https://github.com/muster-io/muster/issues/681)) ([9249e3c](https://github.com/muster-io/muster/commit/9249e3cfd56c3ed6785cd547a87bd0ef1b3cd1cb))
* **gateways:** store contact confirmation codes as a Keyring HMAC ([#687](https://github.com/muster-io/muster/issues/687)) ([f73ecc0](https://github.com/muster-io/muster/commit/f73ecc0cb9961a762e25375577d0dc76c59744cb))
* **groups:** re-render the footers of alert groups whose assignee is renamed or relinked ([#636](https://github.com/muster-io/muster/issues/636)) ([70a9224](https://github.com/muster-io/muster/commit/70a922440334bfe72b7c1f3bf9db28b4a4010442))
* **groups:** re-render the queued final edit of a resolved alert group on configuration changes ([#623](https://github.com/muster-io/muster/issues/623)) ([bd8fd63](https://github.com/muster-io/muster/commit/bd8fd63c6e346f814373b4f9cc3216c781176744))
* **ingest:** warn on the integration when its latest snapshot was rejected ([#532](https://github.com/muster-io/muster/issues/532)) ([95f6e73](https://github.com/muster-io/muster/commit/95f6e739d6d295dd2860d1153498d40add39ba6b))
* **keyring:** lock connections and webhook destinations in id order during key activation ([#612](https://github.com/muster-io/muster/issues/612)) ([6574460](https://github.com/muster-io/muster/commit/6574460c57f56fd8bfb4d355e870a94a7de2ed9a))
* **logging:** list webhook_event as a work value of delivery_work_failed ([#613](https://github.com/muster-io/muster/issues/613)) ([8d90773](https://github.com/muster-io/muster/commit/8d90773971d72a7abd9ec7f82f6e4b0bea6aaed1))
* **mattermost:** authenticate button presses with a per-button callback secret and mask it in the Request log ([#677](https://github.com/muster-io/muster/issues/677)) ([bf7b6da](https://github.com/muster-io/muster/commit/bf7b6dadb0f61c67472dd3f55bfd432263252131))
* **mattermost:** mention the template tokens in loud thread replies ([#661](https://github.com/muster-io/muster/issues/661)) ([12eb8cf](https://github.com/muster-io/muster/commit/12eb8cfad1955f4be67ee39f49cf8604255c3855))
* **messages:** bring storm summaries current on a route rename or language change and reuse pending route re-renders ([#678](https://github.com/muster-io/muster/issues/678)) ([f6794a9](https://github.com/muster-io/muster/commit/f6794a906ccbd86a01d775f6faac0d57414026cd))
* **messages:** re-render open root messages quietly when a destination changes its connection ([#555](https://github.com/muster-io/muster/issues/555)) ([0dfff5d](https://github.com/muster-io/muster/commit/0dfff5d55225a3471df423fae85ea5bceb713208))
* **messages:** re-render open root messages when a route's language, snooze durations or templates, or the link rules change ([#541](https://github.com/muster-io/muster/issues/541)) ([70d6086](https://github.com/muster-io/muster/commit/70d608644bf1d1e53ed31dc143e7114a52ac7361))
* **messages:** re-render open root messages when footer names or account links change ([#548](https://github.com/muster-io/muster/issues/548)) ([f6f271a](https://github.com/muster-io/muster/commit/f6f271a2a1b2ab2fe91f0b32471bc1ab784cd805))
* **messages:** re-render open root messages when organization labels, time zone or a team name change ([#502](https://github.com/muster-io/muster/issues/502)) ([ad565e4](https://github.com/muster-io/muster/commit/ad565e46ed8653daec389b7d266727dd8548afeb))
* **pages:** do not reach people a bridge reply left out for length ([#645](https://github.com/muster-io/muster/issues/645)) ([86af6f3](https://github.com/muster-io/muster/commit/86af6f3f017e95270963e91819dbb932d3c6bf10))
* **pages:** end pages whose replies wait in a broken destination ([#647](https://github.com/muster-io/muster/issues/647)) ([c800728](https://github.com/muster-io/muster/commit/c800728b27e21d29e14f6c6127b806458f21ecc8))
* **pages:** record a team mention or everyone that a page reply leaves out for length ([#726](https://github.com/muster-io/muster/issues/726)) ([70a5b45](https://github.com/muster-io/muster/commit/70a5b45b0916262b70ce36b0b053ad56705aa7e1))
* **routing:** show every destination a group reaches as its level rises in the delivery preview ([#513](https://github.com/muster-io/muster/issues/513)) ([8eecc78](https://github.com/muster-io/muster/commit/8eecc7842a8a36e208e09b587d2f8c0f4c86fd57))
* tighten chart image host detection and route form follow-ups ([#486](https://github.com/muster-io/muster/issues/486)) ([19f99ae](https://github.com/muster-io/muster/commit/19f99aec761172c528af564590a0f718cacb1253))
* **web:** name who holds the contact and align the mentions grid header ([#609](https://github.com/muster-io/muster/issues/609)) ([34a3b22](https://github.com/muster-io/muster/commit/34a3b223b8a13132baa91889edf989127804721c))


### Performance Improvements

* **claims:** update the claimed rows by primary key so generic plans do not scan the table ([#685](https://github.com/muster-io/muster/issues/685)) ([14d93a8](https://github.com/muster-io/muster/commit/14d93a8608504b7e8941b13319169ab60bb6834e))
* **db:** analyze the tables of the schema after migrations apply ([#742](https://github.com/muster-io/muster/issues/742)) ([fbde365](https://github.com/muster-io/muster/commit/fbde3650594f151d36ae628a1f96861b39df30ff))
* **delivery:** give the webhook event and delivery claims a selective generic plan ([#724](https://github.com/muster-io/muster/issues/724)) ([7571d15](https://github.com/muster-io/muster/commit/7571d152d43f2fdbd7c4490f2dd76424e07c48f2))
* **delivery:** make up to four attempts at once per replica when work backs up, in order per Root message and per Connection ([#735](https://github.com/muster-io/muster/issues/735)) ([6e7d4df](https://github.com/muster-io/muster/commit/6e7d4df209af8dfa28576008a4eff0ea2c0d6524))
* **gateways:** attempt the due calls of a round concurrently ([#720](https://github.com/muster-io/muster/issues/720)) ([abd7147](https://github.com/muster-io/muster/commit/abd7147bddd4aa9e4b67b3d9d1ace93bac08c790))
* **groups:** index the alert groups that the team evaluation walks ([#650](https://github.com/muster-io/muster/issues/650)) ([0aafa37](https://github.com/muster-io/muster/commit/0aafa371ec18ac7ce87017cd56bda911f0e447e6))
* **groups:** index the pending deliveries that the open-group walks read ([#651](https://github.com/muster-io/muster/issues/651)) ([daf3aa7](https://github.com/muster-io/muster/commit/daf3aa723d28e35b4fe36ecd857b49c62564c470))
* **groups:** skip the Team and render reads whose answer a Snapshot already knows ([#738](https://github.com/muster-io/muster/issues/738)) ([1df658a](https://github.com/muster-io/muster/commit/1df658a74c1e615be31f5a3aa152d6239810a399))
* **links:** re-render open messages after a lookup table change only when a link rule reads it ([#545](https://github.com/muster-io/muster/issues/545)) ([16b27bc](https://github.com/muster-io/muster/commit/16b27bcf2bb4e8fcbf82716e878637587c8e28dc))


### Dependencies

* **deps:** update dependency @tanstack/react-query to v5.105.0 ([#493](https://github.com/muster-io/muster/issues/493)) ([5167960](https://github.com/muster-io/muster/commit/516796053b6b89c0b20e81d80f13908129d236ef))
* **deps:** update go to 1.27.4 ([#538](https://github.com/muster-io/muster/issues/538)) ([3723b8a](https://github.com/muster-io/muster/commit/3723b8af38eab3326c80950763b13fbb7920086d))
* **deps:** update go-jose to 4.1.6 ([#483](https://github.com/muster-io/muster/issues/483)) ([d103624](https://github.com/muster-io/muster/commit/d1036247ab1d56dcf1ef2d4f02190a1ffb9d8adc))


### Miscellaneous Chores

* release 0.2.0 ([996679f](https://github.com/muster-io/muster/commit/996679f732190fa2790bbc30b4a27c774abc8347))

## [0.1.4](https://github.com/muster-io/muster/compare/v0.1.3...v0.1.4) (2026-10-26)


### Bug Fixes

* **config:** keep the database URL query intact when adding the default sslmode ([#394](https://github.com/muster-io/muster/issues/394)) ([9ea91a7](https://github.com/muster-io/muster/commit/9ea91a7bf19a08162f6566644c66a23fee207bd1))
* **db:** drop pool settings from the session connection derived from MUSTER_DATABASE_URL ([#392](https://github.com/muster-io/muster/issues/392)) ([dfcf563](https://github.com/muster-io/muster/commit/dfcf563b5060473d316fa9abe82a0d4108e1c119))

## [0.1.3](https://github.com/muster-io/muster/compare/v0.1.2...v0.1.3) (2026-10-26)


### Features

* **mattermost:** leave the summary line out of root messages and keep only the attachment ([#366](https://github.com/muster-io/muster/issues/366)) ([0abf6f3](https://github.com/muster-io/muster/commit/0abf6f397d3a5264400e25271980627bdd703128))
* **messages:** write the Owner and other names in the footer as mentions when the account is linked ([#387](https://github.com/muster-io/muster/issues/387)) ([7210552](https://github.com/muster-io/muster/commit/72105526c4bc8b976706063622fa4389fcba6ef0))


### Bug Fixes

* **mattermost:** name the bot and the roles read when the check warns about ephemeral answers ([#386](https://github.com/muster-io/muster/issues/386)) ([03e0984](https://github.com/muster-io/muster/commit/03e09842e02304731611b90b827b91be87a373a0))


### Dependencies

* **deps:** update tanstack ([#383](https://github.com/muster-io/muster/issues/383)) ([e5ba78b](https://github.com/muster-io/muster/commit/e5ba78beffbfe20a0218fa5b0adebaf94a673e9f))
* **deps:** update zod to 4.6.6 ([#377](https://github.com/muster-io/muster/issues/377)) ([1391ff2](https://github.com/muster-io/muster/commit/1391ff2279a3c46885b5550beece5fb599a73172))

## [0.1.2](https://github.com/muster-io/muster/compare/v0.1.1...v0.1.2) (2026-10-22)


### Bug Fixes

* **oidc:** request offline access only from providers that offer it ([#361](https://github.com/muster-io/muster/issues/361)) ([ac1af33](https://github.com/muster-io/muster/commit/ac1af33ef3152467d276072ce9d54a154d75c0ea))

## [0.1.1](https://github.com/muster-io/muster/compare/v0.1.0...v0.1.1) (2026-10-22)


### Features

* **helm:** render extra objects such as an external secret with the release ([#357](https://github.com/muster-io/muster/issues/357)) ([e58d6ab](https://github.com/muster-io/muster/commit/e58d6ab39d38b56e19773ece3fd25ee8cdcf1665))


### Bug Fixes

* **oidc:** keep the groups claim seen at sign-in when the check finds it not advertised ([#354](https://github.com/muster-io/muster/issues/354)) ([40e83c2](https://github.com/muster-io/muster/commit/40e83c257c634e085ce942b7837b03d07e84ab83))

## 0.1.0 (2026-10-21)


### Features

* **accountlinks:** link messenger accounts from the profile and attribute presses ([#202](https://github.com/muster-io/muster/issues/202)) ([4664e48](https://github.com/muster-io/muster/commit/4664e488062a1471a04d09449e5d856e0a5d68ef))
* add release pipeline, container image, Helm chart and compose example ([aa46120](https://github.com/muster-io/muster/commit/aa46120074ebe22e304b41424cc2e61c69a7aa21))
* **api:** add codes to connection and destination check results ([#243](https://github.com/muster-io/muster/issues/243)) ([c276541](https://github.com/muster-io/muster/commit/c276541b0b7f9d60013659801f41fca4497e4d72))
* **api:** add reason codes, link code attempts and heartbeat error classes ([#242](https://github.com/muster-io/muster/issues/242)) ([6c58aa8](https://github.com/muster-io/muster/commit/6c58aa896b29b41a73afe76f12e4d58a42147b15))
* **auth:** add API server with local sign-in, sessions and the bootstrap admin ([#108](https://github.com/muster-io/muster/issues/108)) ([de3e476](https://github.com/muster-io/muster/commit/de3e4764d33d54d1ae9367b418f5d26e17a164f0))
* **auth:** add oidc account linking, conversion to local and background re-checks ([#117](https://github.com/muster-io/muster/issues/117)) ([f5814cc](https://github.com/muster-io/muster/commit/f5814ccd8b45515a9f90fa655021128e9fa58c5b))
* **auth:** add oidc settings, proxy settings and oidc sign-in ([#113](https://github.com/muster-io/muster/issues/113)) ([1306b61](https://github.com/muster-io/muster/commit/1306b61e2ff6eb14f10e6e2177fffe3b130ccfe5))
* **auth:** add totp, the totp policy, system notices and live updates ([#112](https://github.com/muster-io/muster/issues/112)) ([56b87be](https://github.com/muster-io/muster/commit/56b87be8f47afb2dda69a1063afe774284854d15))
* **bridge:** add bridge connections and the bridge protocol client ([#249](https://github.com/muster-io/muster/issues/249)) ([7d381cc](https://github.com/muster-io/muster/commit/7d381cce304f5127372ea9c9891e04af31c6ca9c))
* **bridge:** add bridge destinations and their channel check ([#250](https://github.com/muster-io/muster/issues/250)) ([eb8f89a](https://github.com/muster-io/muster/commit/eb8f89a048b70f184ced2596cef76dbe8cbd32dd))
* **bridge:** deliver alert groups through bridges with idempotent posts ([#251](https://github.com/muster-io/muster/issues/251)) ([716353f](https://github.com/muster-io/muster/commit/716353f8f71bacfa7d025d1681147bbe60bf83ff))
* **bridge:** link messenger accounts through bridges and mention linked people ([#255](https://github.com/muster-io/muster/issues/255)) ([83f2878](https://github.com/muster-io/muster/commit/83f28788b3919ee49858e853f85be2b01c384fbc))
* **bridge:** receive bridge events by polling and push and run text commands ([#253](https://github.com/muster-io/muster/issues/253)) ([fd440f8](https://github.com/muster-io/muster/commit/fd440f8c4a03d3348465095b09dd04bb509becc0))
* **bridge:** republish bridge root messages past the messenger's edit window ([#252](https://github.com/muster-io/muster/issues/252)) ([2f957fa](https://github.com/muster-io/muster/commit/2f957fa71a77caac35e3268b10c407d484b3b484))
* **chart:** add alert rules with unit tests and the grafana dashboard ([#226](https://github.com/muster-io/muster/issues/226)) ([3ccb43b](https://github.com/muster-io/muster/commit/3ccb43bd17f6e41120a9ac082f3ec7ba346c97b1))
* **cli:** add the bridge conformance check ([#262](https://github.com/muster-io/muster/issues/262)) ([91da52e](https://github.com/muster-io/muster/commit/91da52ea7e4613dd75992dc86a9ce2cebc55842c))
* **commands:** snooze until the next working morning or the start of the week ([#300](https://github.com/muster-io/muster/issues/300)) ([e014223](https://github.com/muster-io/muster/commit/e0142239d8dee90be935ec8fd2a10c136766110a))
* **connections:** check a connection before saving it ([#271](https://github.com/muster-io/muster/issues/271)) ([09c84ae](https://github.com/muster-io/muster/commit/09c84aed35c04db4f690866b889795241bf35d57))
* **connections:** check a slack connection before saving it ([#329](https://github.com/muster-io/muster/issues/329)) ([e45aa49](https://github.com/muster-io/muster/commit/e45aa493d6a3069d693c97d1f01dc6473fcdc7e6))
* **delivery:** add error classes, broken destinations and recovery, storms and republication ([#149](https://github.com/muster-io/muster/issues/149)) ([c711902](https://github.com/muster-io/muster/commit/c7119022a01835d8282fd08eca563482939e9b79))
* **delivery:** offer the snooze presets on messenger buttons and in text commands ([#301](https://github.com/muster-io/muster/issues/301)) ([93b1306](https://github.com/muster-io/muster/commit/93b1306980312db1e493b9dd6042b0f706bf0ac4))
* **delivery:** reconcile root messages with limiters, an interactive path and batched threads ([#148](https://github.com/muster-io/muster/issues/148)) ([36ab2df](https://github.com/muster-io/muster/commit/36ab2df24f08794e51abc6d4d3333aec32f02183))
* **delivery:** send the alert group hint when a delivery ends ([#172](https://github.com/muster-io/muster/issues/172)) ([2a6cc06](https://github.com/muster-io/muster/commit/2a6cc0698d71aa1011f5bb611d30aa1d24e9797f))
* **delivery:** style the acknowledge, resolve and still-on-it buttons ([#245](https://github.com/muster-io/muster/issues/245)) ([1bf5d20](https://github.com/muster-io/muster/commit/1bf5d2086fba6c6524a003b4d8d221f1366119cc))
* **destinations:** add destination tests and previews for every type ([#190](https://github.com/muster-io/muster/issues/190)) ([a94a116](https://github.com/muster-io/muster/commit/a94a11628ae21dccaae3d79b6ba1355cdf4a4bd3))
* **groups:** add commands, takeover, refusals and bulk commands ([#145](https://github.com/muster-io/muster/issues/145)) ([cc1b2b2](https://github.com/muster-io/muster/commit/cc1b2b2e19e3898a5e1761308e6c2f9795feae99))
* **groups:** add notes, snooze ends, owner filters and the release of disabled owners ([#146](https://github.com/muster-io/muster/issues/146)) ([9cb3a6d](https://github.com/muster-io/muster/commit/9cb3a6d26e8192f6397c1866cc6f1ffbc6c49b66))
* **groups:** add the alert group lifecycle, the timeline and lifecycle events ([#140](https://github.com/muster-io/muster/issues/140)) ([71d88a3](https://github.com/muster-io/muster/commit/71d88a3d2059055ac79a91a162852a21b64002b6))
* **groups:** add the alert group list, search, counts, statistics, retention and live hints ([#142](https://github.com/muster-io/muster/issues/142)) ([89856ef](https://github.com/muster-io/muster/commit/89856ef4b4ceecbd0559a35024765e85ad8db14e))
* **heartbeat:** add the heartbeat endpoint, leader checks and the stale scan ([#130](https://github.com/muster-io/muster/issues/130)) ([dcdd7d7](https://github.com/muster-io/muster/commit/dcdd7d7e48dba3840f9cfc962d3d01a910780b9a))
* **helm:** read the database password or url from a secret of its own ([#321](https://github.com/muster-io/muster/issues/321)) ([aa11fa4](https://github.com/muster-io/muster/commit/aa11fa451ca8a28cfbb7540cecc2361fb769cff8))
* **ingest:** add integrations, integration tokens and the ingestion endpoint ([#122](https://github.com/muster-io/muster/issues/122)) ([52588ee](https://github.com/muster-io/muster/commit/52588ee3ac3b038720da75c4a0f75effd8478014))
* **ingest:** add internal alerts, the built-in integration, replay and learned routes ([#128](https://github.com/muster-io/muster/issues/128)) ([7825756](https://github.com/muster-io/muster/commit/78257561e3b518cf418d603327175cc204f3692d))
* **ingest:** process snapshots into alerts with gone, truncation and continuation semantics ([#126](https://github.com/muster-io/muster/issues/126)) ([f141a36](https://github.com/muster-io/muster/commit/f141a3671c5499ee9264a17a7301b88603eccfd8))
* **ingest:** take Snapshots from Grafana Alerting's webhook contact point ([#305](https://github.com/muster-io/muster/issues/305)) ([6840a8d](https://github.com/muster-io/muster/commit/6840a8dd6692da757e81424ee2fe9a84b3fce933))
* **keyring:** add master key keyring, key canary and organization defaults ([#105](https://github.com/muster-io/muster/issues/105)) ([680496a](https://github.com/muster-io/muster/commit/680496a5a524a24e61c7ac51c670ef23a24a4774))
* **keyring:** show the keyring status and rotate the master key ([#217](https://github.com/muster-io/muster/issues/217)) ([af417db](https://github.com/muster-io/muster/commit/af417db825dfe2be73f264e0c4161b5a84397a2a))
* **leader:** prune ended sessions and stale sign-in throttles ([#109](https://github.com/muster-io/muster/issues/109)) ([02ca570](https://github.com/muster-io/muster/commit/02ca570696ef6af264ba856d41c4bee66bdaf55f))
* **links:** add link kinds and name the rules of an in_use table ([#158](https://github.com/muster-io/muster/issues/158)) ([a479f55](https://github.com/muster-io/muster/commit/a479f559da1e05a6b2fd7416da86055edc92c776))
* **links:** add lookup tables, link rules and mention settings ([#154](https://github.com/muster-io/muster/issues/154)) ([4ab9609](https://github.com/muster-io/muster/commit/4ab9609b0a3f49862fa125e327fe8073e06c0a17))
* **logging:** add domain logger with log event and metric registries ([#99](https://github.com/muster-io/muster/issues/99)) ([3f1d72f](https://github.com/muster-io/muster/commit/3f1d72fbdaa41f9fb9df45cab34ad36eb54a4988))
* **mattermost:** add mattermost connections, destinations and the destination check ([#159](https://github.com/muster-io/muster/issues/159)) ([94c5023](https://github.com/muster-io/muster/commit/94c50234e650a4e04309d60dd5d03ac4aa312e32))
* **mattermost:** add the mattermost adapter, button callbacks and the delivery problem filter ([#161](https://github.com/muster-io/muster/issues/161)) ([7818264](https://github.com/muster-io/muster/commit/78182643e636fe71ea48aac48cea0ed2aba92b06))
* **messages:** add the template sandbox, the default message, built-in texts and previews ([#152](https://github.com/muster-io/muster/issues/152)) ([7923d45](https://github.com/muster-io/muster/commit/7923d45d3f993bafb4fea301e7daa0af4a7f389f))
* **observability:** add the outgoing heartbeat, system status and the oidc secret expiry alert ([#204](https://github.com/muster-io/muster/issues/204)) ([7077820](https://github.com/muster-io/muster/commit/7077820329144b649a6202ee1e7a46453d828d63))
* **organization:** edit organization settings and the outbound policy ([#214](https://github.com/muster-io/muster/issues/214)) ([0897e4e](https://github.com/muster-io/muster/commit/0897e4e7a958eb915692998f21f0041a7a327c74))
* **outbound:** add outbound HTTP package with address policy and proxies ([#107](https://github.com/muster-io/muster/issues/107)) ([61063d4](https://github.com/muster-io/muster/commit/61063d475180f71c496f3a3c105ec586487ad469))
* **outbound:** identify muster in the user agent of outbound requests ([#264](https://github.com/muster-io/muster/issues/264)) ([3a5100e](https://github.com/muster-io/muster/commit/3a5100ed8db29b44e4fbaaedeb6f2eb9f4cfce9e))
* **requestlog:** record callback requests and the runs of checks ([#273](https://github.com/muster-io/muster/issues/273)) ([4869a9f](https://github.com/muster-io/muster/commit/4869a9f8c474d2413676df6bccd4687ea9e9833a))
* **requestlog:** record outbound requests with their answers ([#272](https://github.com/muster-io/muster/issues/272)) ([9c85246](https://github.com/muster-io/muster/commit/9c852462b78f278807d357ddfc5c6ff788453368))
* **routing:** add routes, matchers, evaluation order, severity levels and route profiles ([#133](https://github.com/muster-io/muster/issues/133)) ([150f489](https://github.com/muster-io/muster/commit/150f489aae74275a863d2f5a65eebb1d2ba5b67a))
* **routing:** add the group key preview and route suggestions ([#134](https://github.com/muster-io/muster/issues/134)) ([5c3d7bc](https://github.com/muster-io/muster/commit/5c3d7bc70c3e63fec9f7fef057c8f914b74fe12a))
* **runtime:** add bootstrap settings, database connections, migrations and listeners ([#102](https://github.com/muster-io/muster/issues/102)) ([93ab7f5](https://github.com/muster-io/muster/commit/93ab7f59b24bb913c0b8a8f0567b6c1d11156e0a))
* **runtime:** add leader election, partition maintenance, downtime recovery and doctor ([#106](https://github.com/muster-io/muster/issues/106)) ([b04c8cb](https://github.com/muster-io/muster/commit/b04c8cbb47d1bd3f1d10bafac9a5ffcc1f336c3f))
* **slack:** add slack connections and the slack web api client ([#323](https://github.com/muster-io/muster/issues/323)) ([f61bdf4](https://github.com/muster-io/muster/commit/f61bdf4aedef53007f88f543c07d6e5b34194e42))
* **slack:** add slack destinations and their channel check ([#324](https://github.com/muster-io/muster/issues/324)) ([10b212f](https://github.com/muster-io/muster/commit/10b212f2080de2b7c36d22f0917e07d8a6353cad))
* **slack:** deliver alert groups to slack channels ([#325](https://github.com/muster-io/muster/issues/325)) ([b42f5c0](https://github.com/muster-io/muster/commit/b42f5c03c9a42b79ffd8eba99a0a4dce9f094a5a))
* **slack:** link slack accounts by a code and mention linked people ([#328](https://github.com/muster-io/muster/issues/328)) ([90e0f29](https://github.com/muster-io/muster/commit/90e0f29502e2bdb27068aa209741c9570e9acf41))
* **slack:** receive slack button presses over http and answer them ([#326](https://github.com/muster-io/muster/issues/326)) ([0d37ba0](https://github.com/muster-io/muster/commit/0d37ba060052b99e3ff0f665ef114fbe698fb9de))
* **slack:** receive slack button presses over socket mode on the leader ([#327](https://github.com/muster-io/muster/issues/327)) ([a49e2a4](https://github.com/muster-io/muster/commit/a49e2a4f24724baf0de9b05068e16c912055c228))
* **telegram:** add button presses with callback answers and the update router lock ([#183](https://github.com/muster-io/muster/issues/183)) ([6bd1537](https://github.com/muster-io/muster/commit/6bd1537df2696a5dbfe2667f94949803ed8ce641))
* **telegram:** add comment threads with the copy buffer and unattached replies ([#182](https://github.com/muster-io/muster/issues/182)) ([c1f9c06](https://github.com/muster-io/muster/commit/c1f9c06370ceab7f0288484c22864052067c8e98))
* **telegram:** add telegram connections with the dry probe, long polling and webhooks ([#173](https://github.com/muster-io/muster/issues/173)) ([4709c2e](https://github.com/muster-io/muster/commit/4709c2e13f6c7a42e07d8ca2dce24e9612125a98))
* **telegram:** add telegram destinations, the destination check and root message posts ([#181](https://github.com/muster-io/muster/issues/181)) ([60b5263](https://github.com/muster-io/muster/commit/60b5263effd249c5793baaf693467212f48fdaba))
* **timers:** add ack timeouts, unclaimed, reminders and auto-unacknowledge ([#199](https://github.com/muster-io/muster/issues/199)) ([4659f7a](https://github.com/muster-io/muster/commit/4659f7a4ff01e7cb24643371f2fd7b12fb6540b8))
* **timers:** add still on it and unack buttons to reminders in mattermost and telegram ([#201](https://github.com/muster-io/muster/issues/201)) ([dc7c22f](https://github.com/muster-io/muster/commit/dc7c22f488337bcfcf06900e31eada0e6fdcb930))
* **tokens:** add personal access tokens, service accounts and token authentication ([#120](https://github.com/muster-io/muster/issues/120)) ([c224e3c](https://github.com/muster-io/muster/commit/c224e3cb930e66da72744cb135a37ce7bc59e5df))
* **users:** add user administration, password setup links and the audit log api ([#110](https://github.com/muster-io/muster/issues/110)) ([4560e0b](https://github.com/muster-io/muster/commit/4560e0b9c1a511379fafd9724c8fabd22fc25891))
* **web:** add ack timeout and reminder settings, unclaimed and still on it ([#200](https://github.com/muster-io/muster/issues/200)) ([51f4683](https://github.com/muster-io/muster/commit/51f4683890131cc6459223f5153e1dba6ad2d1cb))
* **web:** add application shell, sign-in, password setup, totp and profile pages ([#118](https://github.com/muster-io/muster/issues/118)) ([1bf122e](https://github.com/muster-io/muster/commit/1bf122e0e718d90a703204425b995415839b06e1))
* **web:** add bridge connection and destination pages and linking through bridges ([#261](https://github.com/muster-io/muster/issues/261)) ([88216d0](https://github.com/muster-io/muster/commit/88216d09648f569eb764ce77012a28be0fe385cc))
* **web:** add command buttons, dialogs, the note box and bulk selection ([#147](https://github.com/muster-io/muster/issues/147)) ([941ea42](https://github.com/muster-io/muster/commit/941ea42c42f24e31de783502a04337d36d081c9a))
* **web:** add destination pages, route delivery settings, delivery state and the delivery problem filter ([#170](https://github.com/muster-io/muster/issues/170)) ([a80d05e](https://github.com/muster-io/muster/commit/a80d05e0feac69fedc533bffb3f5482008dacc49))
* **web:** add heartbeat settings, state badges and banners ([#132](https://github.com/muster-io/muster/issues/132)) ([279d3b4](https://github.com/muster-io/muster/commit/279d3b4d3f732b3fc575978acd7c232728b3f052))
* **web:** add integration pages, the token dialog and the stored snapshot viewer ([#123](https://github.com/muster-io/muster/issues/123)) ([da66e77](https://github.com/muster-io/muster/commit/da66e77977014a6a9ff83be3e1785002cc9b25fe))
* **web:** add learned alertmanager routes, warnings and the alerts view ([#129](https://github.com/muster-io/muster/issues/129)) ([878605b](https://github.com/muster-io/muster/commit/878605bf6880e3b76e32700230638920fe6c3f01))
* **web:** add messenger accounts to the profile and account links to the user page ([#203](https://github.com/muster-io/muster/issues/203)) ([ddef7ec](https://github.com/muster-io/muster/commit/ddef7ec4a75a9cc562f03cf1659cdf19e2ed7808))
* **web:** add personal access token and service account pages ([#121](https://github.com/muster-io/muster/issues/121)) ([ab1fb74](https://github.com/muster-io/muster/commit/ab1fb7466b4331739c8887ffe8f86d793fa18442))
* **web:** add route message editors, lookup tables and link rules pages ([#156](https://github.com/muster-io/muster/issues/156)) ([c924817](https://github.com/muster-io/muster/commit/c924817c12fcb4ab5002bd24ef88c76befdb7d3d))
* **web:** add slack connection and destination pages and linking slack accounts ([#331](https://github.com/muster-io/muster/issues/331)) ([4b32468](https://github.com/muster-io/muster/commit/4b324681848d89db853dc54202dfd37c9ba6acd4))
* **web:** add telegram connection pages and the telegram destination form ([#184](https://github.com/muster-io/muster/issues/184)) ([b523893](https://github.com/muster-io/muster/commit/b523893d0a0aca02b35daa898ba84b0fa16e0738))
* **web:** add the alert group list and page, usable at phone width ([#143](https://github.com/muster-io/muster/issues/143)) ([8979f6f](https://github.com/muster-io/muster/commit/8979f6fb0dc314eb34a797f65881886ac2912bfe))
* **web:** add the destination test and preview panels ([#195](https://github.com/muster-io/muster/issues/195)) ([829828b](https://github.com/muster-io/muster/commit/829828b3b9a94107ee516f40e3d2e9c98ed4e5e2))
* **web:** add the mattermost connection pages ([#168](https://github.com/muster-io/muster/issues/168)) ([d303aa8](https://github.com/muster-io/muster/commit/d303aa81c9e598c26cfa379c8893e0973d6c3994))
* **web:** add the organization settings pages under one organization entry ([#218](https://github.com/muster-io/muster/issues/218)) ([53d86ab](https://github.com/muster-io/muster/commit/53d86ab28e29c9614eeac236e59c54ec5953885d))
* **web:** add the outgoing webhook destination form with secrets and signing secret actions ([#188](https://github.com/muster-io/muster/issues/188)) ([c8ae2dd](https://github.com/muster-io/muster/commit/c8ae2dd3bf9240ca1460c13993eff17c531b7731))
* **web:** add the request log tab and the record view ([#274](https://github.com/muster-io/muster/issues/274)) ([ff4b8a5](https://github.com/muster-io/muster/commit/ff4b8a58f4da76279489f5bbc1387ca85eba3c59))
* **web:** add the routes list, route editor, matcher builder and group key preview ([#135](https://github.com/muster-io/muster/issues/135)) ([72093b1](https://github.com/muster-io/muster/commit/72093b10f26c27469367c3979435a39b524b5c80))
* **web:** add the statistics page, route lifecycle settings and delete dialog additions ([#144](https://github.com/muster-io/muster/issues/144)) ([8ea5677](https://github.com/muster-io/muster/commit/8ea56774015416c361af8ad78800ad8de3c3dc56))
* **web:** add the system status page and the outgoing heartbeat settings ([#211](https://github.com/muster-io/muster/issues/211)) ([67f7d8e](https://github.com/muster-io/muster/commit/67f7d8eca7d07d0075a157ad8bab9fefd458dd14))
* **web:** add users, oidc settings, security and audit log pages ([#119](https://github.com/muster-io/muster/issues/119)) ([a989e8d](https://github.com/muster-io/muster/commit/a989e8d33d6a282ed13d8d5ac26548bb861426c5))
* **web:** compact the top navigation with access and organization groups ([#219](https://github.com/muster-io/muster/issues/219)) ([e977882](https://github.com/muster-io/muster/commit/e97788227ebfbdc720410b8e6cb04279042172dd))
* **webhooks:** add the outgoing webhook events mode with signing and secrets ([#175](https://github.com/muster-io/muster/issues/175)) ([da6dd9e](https://github.com/muster-io/muster/commit/da6dd9e54b791f9473f17dff67dbfa8f567e9377))
* **webhooks:** add the outgoing webhook template mode with extraction and threads ([#186](https://github.com/muster-io/muster/issues/186)) ([3b06982](https://github.com/muster-io/muster/commit/3b0698205e216432dcf600a126e5167a7710ed19))
* **web:** label connections and destinations and warn about duplicate chats ([#207](https://github.com/muster-io/muster/issues/207)) ([d8cd846](https://github.com/muster-io/muster/commit/d8cd846b080727fb9976a3f7f15612f5c247abed))
* **web:** link complex fields and problems to their guides ([#351](https://github.com/muster-io/muster/issues/351)) ([f3370b1](https://github.com/muster-io/muster/commit/f3370b1b9f46e174535d81cac487922e355f15a7))
* **web:** link page titles to the documentation of the running version ([#347](https://github.com/muster-io/muster/issues/347)) ([0317f01](https://github.com/muster-io/muster/commit/0317f01256e4991e2472fa61f44f8175592ff482))
* **web:** link the organization, access and profile pages to the documentation ([#353](https://github.com/muster-io/muster/issues/353)) ([33b7647](https://github.com/muster-io/muster/commit/33b764759b449f7e4ad154ae59ef8dc974eaa876))
* **web:** offer the snooze presets in the snooze dialog and set the working week ([#302](https://github.com/muster-io/muster/issues/302)) ([c77f9bb](https://github.com/muster-io/muster/commit/c77f9bb00b44053b622bea271489d31aeb3a5df4))
* **web:** show whether live updates are connected in the header ([#303](https://github.com/muster-io/muster/issues/303)) ([50198a0](https://github.com/muster-io/muster/commit/50198a0a198b192dc8f02a88ec4223884662e543))


### Bug Fixes

* **accountlinks:** lock the user before the link request for token links ([#285](https://github.com/muster-io/muster/issues/285)) ([35c4b5d](https://github.com/muster-io/muster/commit/35c4b5ddb231960aa05017b8a3e2ccf37f4143e8))
* **api:** round learned route intervals once and report matcher regexp errors as typed ([#131](https://github.com/muster-io/muster/issues/131)) ([e6cc135](https://github.com/muster-io/muster/commit/e6cc13538e68751a68cd3b056c9b68ab2af8269c))
* **auth:** explain that sign-in needs https or localhost ([#319](https://github.com/muster-io/muster/issues/319)) ([9f81cf4](https://github.com/muster-io/muster/commit/9f81cf4c741bddf82715a45769059a14d506752a))
* **db:** ignore every PG environment variable when connecting ([#320](https://github.com/muster-io/muster/issues/320)) ([10003ab](https://github.com/muster-io/muster/commit/10003abbfd829c0d58088241b16fed27940bcaa3))
* **delivery:** log the status and masked error of a failed delivery attempt ([#278](https://github.com/muster-io/muster/issues/278)) ([518a1af](https://github.com/muster-io/muster/commit/518a1af778d72aa9f4a0446efa3cf7087b7d2021))
* **delivery:** take alert group and delivery locks in one order ([#205](https://github.com/muster-io/muster/issues/205)) ([4892e6b](https://github.com/muster-io/muster/commit/4892e6b19aa5b166231e240d41c97156e73a9959))
* **delivery:** treat a database error after the interactive budget ends as the end of the context ([#213](https://github.com/muster-io/muster/issues/213)) ([b3258b6](https://github.com/muster-io/muster/commit/b3258b6a4a128e8c6ceef4f8884b543e26c6fcd7))
* **deps:** update go modules (non-major) ([#87](https://github.com/muster-io/muster/issues/87)) ([9ff94e6](https://github.com/muster-io/muster/commit/9ff94e67a109e6f3c71e95498761351da6f7017f))
* **deps:** update react to v19.3.1 ([#282](https://github.com/muster-io/muster/issues/282)) ([9f61cd7](https://github.com/muster-io/muster/commit/9f61cd767b099cf0cbc8173a6583287287966799))
* **deps:** update tanstack ([#283](https://github.com/muster-io/muster/issues/283)) ([dfbac9a](https://github.com/muster-io/muster/commit/dfbac9abbdadc74ff896d4320c0e5d85a3c627cd))
* **groups:** group firing alerts that have no alert group ([#141](https://github.com/muster-io/muster/issues/141)) ([22446ff](https://github.com/muster-io/muster/commit/22446ffc10fb02d898102d02bae04acc17c43bcc))
* **helm:** sleep before shutdown in the chart and require Kubernetes 1.30 ([d33501a](https://github.com/muster-io/muster/commit/d33501a7577b8c205af348402ef9a08f38c3c1a8))
* **ingest:** release an integration claimed while the worker stops ([#277](https://github.com/muster-io/muster/issues/277)) ([a40673e](https://github.com/muster-io/muster/commit/a40673eaedf9bd9a2a3250a8466707503fffcb44))
* **integrations:** tell users to keep a catch-all route after the muster route ([#127](https://github.com/muster-io/muster/issues/127)) ([d516550](https://github.com/muster-io/muster/commit/d51655096f3921a9c7339dce57937c0e35d3dccf))
* **internalalerts:** keep destination names current after a rename ([#187](https://github.com/muster-io/muster/issues/187)) ([8c10266](https://github.com/muster-io/muster/commit/8c102666b6a54834131d91952f3b331f8d18b61e))
* **keyring:** keep the keys of superseded bridge buttons in use ([#254](https://github.com/muster-io/muster/issues/254)) ([07254bb](https://github.com/muster-io/muster/commit/07254bba501e4efc2bb3742629f6fb33c61c1dfb))
* **links:** refuse renaming a lookup table in use and record the lookup limits ([#155](https://github.com/muster-io/muster/issues/155)) ([47c3d03](https://github.com/muster-io/muster/commit/47c3d039ba6c2a8236851008b8baf759c6b64391))
* **links:** yield no explore link without an environment or cluster label ([#162](https://github.com/muster-io/muster/issues/162)) ([4d70a81](https://github.com/muster-io/muster/commit/4d70a81d4c4782747e378895457f510c0c86c4b3))
* **mattermost:** fall back to ephemeral_text when a press answer cannot be posted ([#163](https://github.com/muster-io/muster/issues/163)) ([0630ba4](https://github.com/muster-io/muster/commit/0630ba4a82b82467cc353b65f3b13e6aceb09e64))
* **metrics:** create the ingest, template error and delivered series at zero ([#227](https://github.com/muster-io/muster/issues/227)) ([e0bcbab](https://github.com/muster-io/muster/commit/e0bcbab30e544085976c09aa503ec24dcbc99cc4))
* **slack:** cut the network connection of a socket whose closure Slack does not answer ([#349](https://github.com/muster-io/muster/issues/349)) ([427a928](https://github.com/muster-io/muster/commit/427a9285e27db70efcfb0d51743be2f2c2527509))
* **slack:** keep a socket whose hello came before a disconnect and match envelope records by id ([#346](https://github.com/muster-io/muster/issues/346)) ([2e815c9](https://github.com/muster-io/muster/commit/2e815c91e323ab054ae7dda3d60de98056997eca))
* **slack:** refuse link codes with messages_tab_disabled and neutralize template mentions in mrkdwn previews ([#332](https://github.com/muster-io/muster/issues/332)) ([562400b](https://github.com/muster-io/muster/commit/562400b78da77468d23c90fea5446698668471c2))
* **slack:** say one slack app per connection in the shared-app hint ([#334](https://github.com/muster-io/muster/issues/334)) ([488ca84](https://github.com/muster-io/muster/commit/488ca8427177dbe6ee0562b7bf035cc8fe6ed746))
* **telegram:** reschedule edits during a press and cap concurrent updates ([#185](https://github.com/muster-io/muster/issues/185)) ([806eaa6](https://github.com/muster-io/muster/commit/806eaa6475c10dbf806426a6dd73d28c236f98c3))
* **templates:** give empty text for a missing label or annotation in every template ([#350](https://github.com/muster-io/muster/issues/350)) ([7816566](https://github.com/muster-io/muster/commit/78165665466595a80b52b50ff0eb351246c7fcad))
* **web:** hide repeated check details, label bridge fields in the audit log and stop reading deleted connections ([#279](https://github.com/muster-io/muster/issues/279)) ([30919fb](https://github.com/muster-io/muster/commit/30919fb56a86a84ed248b85545805ebe147cbeb9))


### Performance Improvements

* **ingest:** process alertmanager groups of an integration in parallel ([#164](https://github.com/muster-io/muster/issues/164)) ([1dd0dc7](https://github.com/muster-io/muster/commit/1dd0dc7d9985c645ebc24ca7a4da2f1bef97f864))
* **web:** split the bundle by route and name every audited field ([#124](https://github.com/muster-io/muster/issues/124)) ([93be32d](https://github.com/muster-io/muster/commit/93be32de0d801fd2238e3aacc5f86f2e236e141e))


### Dependencies

* add script that syncs story contracts to GitHub issues ([53725fc](https://github.com/muster-io/muster/commit/53725fc5c721ad22fa572ac9757bfa4aba594447))
* **deps:** update go to 1.27.3 ([#343](https://github.com/muster-io/muster/issues/343)) ([118d5de](https://github.com/muster-io/muster/commit/118d5defb7e403a5589e482a632c2f57476cb5af))
* **deps:** update the go toolchain to 1.27.2 ([#171](https://github.com/muster-io/muster/issues/171)) ([ff03966](https://github.com/muster-io/muster/commit/ff039666d3127a0953d58151f7ec84507d0e15f6))

<!-- Maintained by release-please from the conventional commits of merged pull requests. Do not edit by hand. -->
