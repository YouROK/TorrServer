package template

import (
	"github.com/gin-gonic/gin"
)

func RouteWebPages(route gin.IRouter) {
	route.GET("/", func(c *gin.Context) {
		serve(c, Indexhtml, `"9f3de2fdf6a91a65cc6bdf52e8ea22c5"`, "text/html; charset=utf-8", false)
	})

	route.GET("/apple-splash-1125-2436.jpg", func(c *gin.Context) {
		serve(c, Applesplash11252436jpg, `"b072a5c7f4bf6543047832f48727cadf"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1136-640.jpg", func(c *gin.Context) {
		serve(c, Applesplash1136640jpg, `"0cd7441f106b8ab38d91a2daf41a15ce"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1170-2532.jpg", func(c *gin.Context) {
		serve(c, Applesplash11702532jpg, `"219cbb759d95258fd39016dfdb9c46ac"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1242-2208.jpg", func(c *gin.Context) {
		serve(c, Applesplash12422208jpg, `"5d5626ef434462c524743f8feba8f044"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1242-2688.jpg", func(c *gin.Context) {
		serve(c, Applesplash12422688jpg, `"4c3e0fc8b8977d871957e485e3ce3682"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1284-2778.jpg", func(c *gin.Context) {
		serve(c, Applesplash12842778jpg, `"10c66768bd916827af62a27544800e6f"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1334-750.jpg", func(c *gin.Context) {
		serve(c, Applesplash1334750jpg, `"96fd6342aeb7fc3d64e6ce84f8254a99"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1536-2048.jpg", func(c *gin.Context) {
		serve(c, Applesplash15362048jpg, `"b2e069ae1510892eae6889631cf62f2b"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1620-2160.jpg", func(c *gin.Context) {
		serve(c, Applesplash16202160jpg, `"2589cbf873358c173ca404c24c27da23"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1668-2224.jpg", func(c *gin.Context) {
		serve(c, Applesplash16682224jpg, `"c4b7f1392c044d13d800a18d5ad90fbd"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1668-2388.jpg", func(c *gin.Context) {
		serve(c, Applesplash16682388jpg, `"b11c192022a561aa808871e542e5ffd9"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-1792-828.jpg", func(c *gin.Context) {
		serve(c, Applesplash1792828jpg, `"a368fbe2d834058c7b3659cee99da7fc"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2048-1536.jpg", func(c *gin.Context) {
		serve(c, Applesplash20481536jpg, `"e540631e2b6aa44917f222e2f19af01f"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2048-2732.jpg", func(c *gin.Context) {
		serve(c, Applesplash20482732jpg, `"ad46bceed55418fb8f7bcf6015114b1a"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2160-1620.jpg", func(c *gin.Context) {
		serve(c, Applesplash21601620jpg, `"82f21636f4b10fd8f588872de332c185"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2208-1242.jpg", func(c *gin.Context) {
		serve(c, Applesplash22081242jpg, `"ccea6a47122632c83e74f58b4de8f5e7"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2224-1668.jpg", func(c *gin.Context) {
		serve(c, Applesplash22241668jpg, `"86d67525e6ea4e96b6d1346158ad95c5"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2388-1668.jpg", func(c *gin.Context) {
		serve(c, Applesplash23881668jpg, `"af49a8a295b547495aeeced692f5087e"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2436-1125.jpg", func(c *gin.Context) {
		serve(c, Applesplash24361125jpg, `"597ffbccdf0c532b1f7d819d91b1d206"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2532-1170.jpg", func(c *gin.Context) {
		serve(c, Applesplash25321170jpg, `"2d11e6560f2663a514c4b4efaca6a195"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2688-1242.jpg", func(c *gin.Context) {
		serve(c, Applesplash26881242jpg, `"be4199478c1db570ad90bba846cd2873"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2732-2048.jpg", func(c *gin.Context) {
		serve(c, Applesplash27322048jpg, `"5f0cb69d6fbbc4df993fb4d409bf997c"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-2778-1284.jpg", func(c *gin.Context) {
		serve(c, Applesplash27781284jpg, `"a9825e370d0337192896add96a059ee3"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-640-1136.jpg", func(c *gin.Context) {
		serve(c, Applesplash6401136jpg, `"1fc2f0d0ac21b6fa9f4ba0dda372c132"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-750-1334.jpg", func(c *gin.Context) {
		serve(c, Applesplash7501334jpg, `"8980f5b3456434a3e011a8f1fe7c731d"`, "image/jpeg", false)
	})

	route.GET("/apple-splash-828-1792.jpg", func(c *gin.Context) {
		serve(c, Applesplash8281792jpg, `"5ede9517a4db7191eb6ee7ed2e50ac24"`, "image/jpeg", false)
	})

	route.GET("/asset-manifest.json", func(c *gin.Context) {
		serve(c, Assetmanifestjson, `"6115476ffdaec427b239aee2297936f9"`, "application/json", false)
	})

	route.GET("/browserconfig.xml", func(c *gin.Context) {
		serve(c, Browserconfigxml, `"2192958eb6798cc05ecc87827dd6dc22"`, "text/xml; charset=utf-8", false)
	})

	route.GET("/dlnaicon-120.png", func(c *gin.Context) {
		serve(c, Dlnaicon120png, `"67a45f94d1a4152fb3e5775233c1727b"`, "image/png", false)
	})

	route.GET("/dlnaicon-48.png", func(c *gin.Context) {
		serve(c, Dlnaicon48png, `"43606aae8ab592f500ae131c01096996"`, "image/png", false)
	})

	route.GET("/favicon-16x16.png", func(c *gin.Context) {
		serve(c, Favicon16x16png, `"a3c80bce9f95b5a11c777fde112864e9"`, "image/png", false)
	})

	route.GET("/favicon-32x32.png", func(c *gin.Context) {
		serve(c, Favicon32x32png, `"3cff3f9b71a2ead9027e412fbc5b4ff6"`, "image/png", false)
	})

	route.GET("/favicon.ico", func(c *gin.Context) {
		serve(c, Faviconico, `"1de308e1a412855dbb28ff197c2bdeed"`, "image/vnd.microsoft.icon", false)
	})

	route.GET("/icon.png", func(c *gin.Context) {
		serve(c, Iconpng, `"f5d3684f398db751b8c9782120151baf"`, "image/png", false)
	})

	route.GET("/index.html", func(c *gin.Context) {
		serve(c, Indexhtml, `"9f3de2fdf6a91a65cc6bdf52e8ea22c5"`, "text/html; charset=utf-8", false)
	})

	route.GET("/logo.png", func(c *gin.Context) {
		serve(c, Logopng, `"d5216513809c841e9f6f3b51cbd1997f"`, "image/png", false)
	})

	route.GET("/lord-icon-2.0.2.js", func(c *gin.Context) {
		serve(c, Lordicon202js, `"c4f3c8819396edbaab975c9a6c9ed1d4"`, "application/javascript; charset=utf-8", false)
	})

	route.GET("/mstile-150x150.png", func(c *gin.Context) {
		serve(c, Mstile150x150png, `"c460a2b542f4d5d8cfaeaac4c86508f7"`, "image/png", false)
	})

	route.GET("/site.webmanifest", func(c *gin.Context) {
		serve(c, Sitewebmanifest, `"4e6d8dab1e49da95196c9120dc3f0caa"`, "application/manifest+json", false)
	})

	route.GET("/static/js/main.77113048.js", func(c *gin.Context) {
		serve(c, Staticjsmain77113048js, `"1f482d09d33066475ba88ea221cf8aa1"`, "application/javascript; charset=utf-8", true)
	})

	route.GET("/static/js/main.77113048.js.LICENSE.txt", func(c *gin.Context) {
		serve(c, Staticjsmain77113048jsLICENSEtxt, `"4e6872dfa1774733ba3c6ad9aad122eb"`, "text/plain; charset=utf-8", true)
	})

	route.GET("/static/js/main.77113048.js.map", func(c *gin.Context) {
		serve(c, Staticjsmain77113048jsmap, `"2bb050c8ac41c75fc63d14a7af7e718a"`, "application/json", true)
	})
}
