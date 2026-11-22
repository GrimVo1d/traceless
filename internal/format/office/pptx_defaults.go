package office

// Default Office theme and layouts from the python-pptx distribution. A digest
// identifies the complete decompressed part, including every attribute and byte.
var officeLayoutHashes = map[string]string{
	"/ppt/presProps.xml":                             "b42af61236cda9ea4d781f60908296da476489b2828df32fc9625d996808087b",
	"/ppt/printerSettings/printerSettings1.bin":      "d7768f87e07d29634782e448ece1cddd05a52b9499254222b1190bc8f6dc579e",
	"/ppt/slideLayouts/_rels/slideLayout1.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout10.xml.rels": "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout11.xml.rels": "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout2.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout3.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout4.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout5.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout6.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout7.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout8.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/_rels/slideLayout9.xml.rels":  "7c1f290acd6ca3ce664fe95aaf0b129bbb3cbf2b75c8d09905a2821641981027",
	"/ppt/slideLayouts/slideLayout1.xml":             "25c93a2f186df69897585729d52fc610349e29dcf0b5b6080160df6490698709",
	"/ppt/slideLayouts/slideLayout10.xml":            "1f8304c9d6c08ff9bd41b639d0c7e866b6515f61e6081c9ccc89ed8d0f8b4194",
	"/ppt/slideLayouts/slideLayout11.xml":            "355ac266c2671b83b662759afb0ee0ecfb7cdd6ec936019ecef60dbc95c14dac",
	"/ppt/slideLayouts/slideLayout2.xml":             "5f800acd9e43b9b438c987bd71cf0966b27ad02ce8df14df80708510cbd700be",
	"/ppt/slideLayouts/slideLayout3.xml":             "e83a85b737e1447051ac7fd9bbaaba4ac1b4210cfc630cdcfcdbc191fdb141d1",
	"/ppt/slideLayouts/slideLayout4.xml":             "1ebe316051a0caaac0e972989a7591e66d1fbb4a0764fe984c31a4ab5b6554bf",
	"/ppt/slideLayouts/slideLayout5.xml":             "3df8e6f498622ef440f5568a2c967c97f47c74b46b47a976304c7b7c9ab54c74",
	"/ppt/slideLayouts/slideLayout6.xml":             "18e5b26c6f7c30dabe0b294faf38b2d2ef60ae778fbba9c3fe71f6560143a402",
	"/ppt/slideLayouts/slideLayout7.xml":             "e4d86b009a8ca6ca9ecfadc97c68b7123b60544df09a7ea42864a4f5f74ce09c",
	"/ppt/slideLayouts/slideLayout8.xml":             "950b9d16468d58fe59a8c0aeb17a03b7d18a9f5bbeac438e38a2248462a72cbe",
	"/ppt/slideLayouts/slideLayout9.xml":             "4e9439878755a7faea188d684939b2fb7d26b7e09086e792789f9137ca353e15",
	"/ppt/slideMasters/_rels/slideMaster1.xml.rels":  "52e5efa51d86e5426d78ad9b143b863e71d00c269f6494e759cf0b3adc900116",
	"/ppt/slideMasters/slideMaster1.xml":             "44cc65956f47c1cf689803dcc7a1d9225c93d3fd90754a9f85e2bdcea27565bc",
	"/ppt/tableStyles.xml":                           "0e7ac03251337ecbaf6c8ca13619db1caeda5c90c4e3210d45d6c3f5df4de103",
	"/ppt/theme/theme1.xml":                          "4c3412087e8fa20cf5642f42e69f1e733881c28611a2bdd4622654ee313d214e",
	"/ppt/viewProps.xml":                             "f2e3578e8a2a2607ca7f850d99f2cbe5f22806084c8e519bb754388ed7ebdb69",
}

const officeDefaultTextStyle = `<p:defaultTextStyle><a:defPPr><a:defRPr lang="en-US"/></a:defPPr><a:lvl1pPr marL="0" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl1pPr><a:lvl2pPr marL="457200" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl2pPr><a:lvl3pPr marL="914400" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl3pPr><a:lvl4pPr marL="1371600" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl4pPr><a:lvl5pPr marL="1828800" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl5pPr><a:lvl6pPr marL="2286000" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl6pPr><a:lvl7pPr marL="2743200" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl7pPr><a:lvl8pPr marL="3200400" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl8pPr><a:lvl9pPr marL="3657600" algn="l" defTabSz="457200" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl9pPr></p:defaultTextStyle>`

var notesLayoutHashes = map[string]string{
	"/ppt/notesMasters/notesMaster1.xml":            "970fd6eed1e6c9ce4ccf270a6ed26e381f852de88d22d5eff8cf75f383b85311",
	"/ppt/notesMasters/_rels/notesMaster1.xml.rels": "e04df15e1a39b683aba4f1c1d05d09619c02d0eb334bbb9f9ec15d3c3f6f556c",
	"/ppt/theme/theme2.xml":                         "3d2fb2883cfcaa95ba6d9bc7d6203b2487dec9c04cf22cc12ee8b899e7f505a5",
}

const defaultPreviewHash = "116f9aa8ea038e39ef47ee99a23592ab569cf77feafecd0a30e222369e931d25"
