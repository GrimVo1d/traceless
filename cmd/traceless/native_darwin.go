//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/resource.h>
#include <sandbox.h>
#include <mach/mach.h>
#include <pthread.h>
#include <unistd.h>

// Darwin does not enforce a portable address-space limit. Stop the
// isolated worker if framework allocations exceed its resident budget.
static void *watchMemory(void *unused) {
    for (;;) {
        mach_task_basic_info_data_t info;
        mach_msg_type_number_t count=MACH_TASK_BASIC_INFO_COUNT;
        if (task_info(mach_task_self(), MACH_TASK_BASIC_INFO,
                      (task_info_t)&info, &count) != KERN_SUCCESS ||
            info.resident_size > (768ULL<<20)) _exit(1);
        usleep(20000);
    }
}

static int renderPages(void) {
    struct rlimit cpu = {45,45};
    if (setrlimit(RLIMIT_CPU,&cpu)) return 1;
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    if (sandbox_init("(version 1)(allow default)(deny file-write* network* process-exec process-fork)(deny file-read* (subpath \"/Users\") (subpath \"/Volumes\"))", 0, NULL)) return 1;
#pragma clang diagnostic pop
    pthread_t monitor;
    if (pthread_create(&monitor,NULL,watchMemory,NULL)) return 1;
    size_t cap = (32<<20)+1;
    void *buf = malloc(cap);
    if (!buf) return 1;
    size_t n = fread(buf,1,cap,stdin);
    if (!n || n==cap || !feof(stdin)) return 1;
    CGDataProviderRef src=CGDataProviderCreateWithData(NULL,buf,n,NULL);
    if (!src) return 1;
    CGPDFDocumentRef doc=CGPDFDocumentCreateWithProvider(src);
    if (!doc || CGPDFDocumentIsEncrypted(doc)) return 1;
    size_t count=CGPDFDocumentGetNumberOfPages(doc), left=(96<<20)/3;
    if (!count || count>512) return 1;
    CGColorSpaceRef rgb=CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!rgb) return 1;
    for (size_t i=1;i<=count;i++) {
        CGPDFPageRef page=CGPDFDocumentGetPage(doc,i);
        if (!page) return 1;
        CGRect box=CGPDFPageGetBoxRect(page,kCGPDFCropBox);
        double x=ceil(2*box.size.width), y=ceil(2*box.size.height);
        if (!(x>0 && x<=28800 && y>0 && y<=28800 && x*y<=12000000 && x*y<=left)) return 1;
        int angle=CGPDFPageGetRotationAngle(page);
        if (angle%90) return 1;
        size_t w=angle%180 ? y:x,h=angle%180 ? x:y;
        left-=w*h;
        unsigned char *pixels=malloc(w*h*4);
        if (!pixels) return 1;
        CGContextRef ctx=CGBitmapContextCreate(pixels,w,h,8,w*4,rgb,kCGImageAlphaNoneSkipLast|kCGBitmapByteOrder32Big);
        if (!ctx) return 1;
        CGRect dest=CGRectMake(0,0,w,h);
        CGContextSetRGBFillColor(ctx,1,1,1,1);
        CGContextFillRect(ctx,dest);
        CGContextConcatCTM(ctx,CGPDFPageGetDrawingTransform(page,kCGPDFCropBox,dest,0,true));
        CGContextDrawPDFPage(ctx,page);
        CGContextRelease(ctx);
        for(size_t j=0;j<w*h;j++) for(int k=0;k<3;k++) pixels[3*j+k]=pixels[4*j+k];
        printf("P6\n%zu %zu\n255\n",w,h);
        if (fwrite(pixels,3,w*h,stdout)!=w*h) return 1;
        free(pixels);
    }
    return fflush(stdout)!=0;
}
*/
import "C"

import (
	"context"
	"os"
	"os/exec"
)

// Run the system decoder in a short-lived child, isolated from file publication.
func init() {
	if len(os.Args) == 2 && os.Args[1] == "__pdf_pixels" {
		os.Exit(int(C.renderPages()))
	}
	nativePDF = func(ctx context.Context) (*exec.Cmd, error) {
		path, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return exec.CommandContext(ctx, path, "__pdf_pixels"), nil
	}
}
