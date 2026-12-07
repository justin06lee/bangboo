//go:build darwin && cgo

#import <Accelerate/Accelerate.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <Foundation/Foundation.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#include <pthread.h>

#include "display_darwin_live.h"

// The newest frame, kept as the system handed it (one buffer of its pool held
// at a time) and numbered, and whether the stream has stopped by itself.
static pthread_mutex_t live_mu = PTHREAD_MUTEX_INITIALIZER;
static CVPixelBufferRef live_latest = NULL;
static uint64_t live_seq = 0;
static int live_dead = 0;
static id live_stream = nil; // SCStream
static id live_output = nil; // BBLiveOutput
static dispatch_queue_t live_queue = NULL;

API_AVAILABLE(macos(12.3))
@interface BBLiveOutput : NSObject <SCStreamOutput, SCStreamDelegate>
@end

@implementation BBLiveOutput
- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sample ofType:(SCStreamOutputType)type {
	if (type != SCStreamOutputTypeScreen || !CMSampleBufferIsValid(sample)) return;
	// an idle or blank frame carries no new picture
	CFArrayRef atts = CMSampleBufferGetSampleAttachmentsArray(sample, false);
	if (atts && CFArrayGetCount(atts) > 0) {
		CFDictionaryRef a = (CFDictionaryRef)CFArrayGetValueAtIndex(atts, 0);
		CFNumberRef st = (CFNumberRef)CFDictionaryGetValue(a, (__bridge CFStringRef)SCStreamFrameInfoStatus);
		int status = SCFrameStatusComplete;
		if (st) CFNumberGetValue(st, kCFNumberIntType, &status);
		if (status != SCFrameStatusComplete) return;
	}
	CVPixelBufferRef pb = CMSampleBufferGetImageBuffer(sample);
	if (!pb) return;
	CVPixelBufferRetain(pb);
	pthread_mutex_lock(&live_mu);
	if (live_latest) CVPixelBufferRelease(live_latest);
	live_latest = pb;
	live_seq++;
	pthread_mutex_unlock(&live_mu);
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
	pthread_mutex_lock(&live_mu);
	live_dead = 1;
	pthread_mutex_unlock(&live_mu);
}
@end

int bb_live_start(int w, int h, int fps, int cursor) {
	if (@available(macOS 12.3, *)) {
		@autoreleasepool {
			bb_live_stop();
			__block SCShareableContent *content = nil;
			dispatch_semaphore_t got = dispatch_semaphore_create(0);
			[SCShareableContent getShareableContentExcludingDesktopWindows:NO
			                                           onScreenWindowsOnly:YES
			                                             completionHandler:^(SCShareableContent *c, NSError *e) {
				content = c;
				dispatch_semaphore_signal(got);
			}];
			if (dispatch_semaphore_wait(got, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC)) != 0 || !content)
				return BB_LIVE_FAILED;
			SCDisplay *display = nil;
			for (SCDisplay *d in content.displays) {
				if (d.displayID == CGMainDisplayID()) display = d;
			}
			if (!display) return BB_LIVE_FAILED;

			SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:display excludingWindows:@[]];
			SCStreamConfiguration *config = [[SCStreamConfiguration alloc] init];
			config.width = (size_t)w;
			config.height = (size_t)h;
			config.minimumFrameInterval = CMTimeMake(1, fps > 0 ? fps : 30);
			config.pixelFormat = kCVPixelFormatType_32BGRA;
			config.showsCursor = cursor ? YES : NO;
			config.queueDepth = 5;

			BBLiveOutput *output = [[BBLiveOutput alloc] init];
			SCStream *stream = [[SCStream alloc] initWithFilter:filter configuration:config delegate:output];
			if (!live_queue) live_queue = dispatch_queue_create("bangboo.live", DISPATCH_QUEUE_SERIAL);
			NSError *err = nil;
			if (![stream addStreamOutput:output type:SCStreamOutputTypeScreen sampleHandlerQueue:live_queue error:&err])
				return BB_LIVE_FAILED;

			__block BOOL started = NO;
			dispatch_semaphore_t done = dispatch_semaphore_create(0);
			[stream startCaptureWithCompletionHandler:^(NSError *e) {
				started = (e == nil);
				dispatch_semaphore_signal(done);
			}];
			if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC)) != 0 || !started)
				return BB_LIVE_FAILED;

			pthread_mutex_lock(&live_mu);
			live_stream = stream;
			live_output = output;
			live_dead = 0;
			pthread_mutex_unlock(&live_mu);
			return BB_LIVE_OK;
		}
	}
	return BB_LIVE_MISSING;
}

int bb_live_frame(uint8_t *dst, int w, int h, uint64_t *seq) {
	pthread_mutex_lock(&live_mu);
	if (live_dead || !live_stream) {
		pthread_mutex_unlock(&live_mu);
		return BB_LIVE_FAILED;
	}
	if (!live_latest || live_seq == *seq) {
		pthread_mutex_unlock(&live_mu);
		return BB_LIVE_NONE;
	}
	CVPixelBufferRef pb = CVPixelBufferRetain(live_latest);
	uint64_t n = live_seq;
	pthread_mutex_unlock(&live_mu);

	int rc = BB_LIVE_OK;
	if ((int)CVPixelBufferGetWidth(pb) != w || (int)CVPixelBufferGetHeight(pb) != h) {
		rc = BB_LIVE_SIZE;
	} else {
		CVPixelBufferLockBaseAddress(pb, kCVPixelBufferLock_ReadOnly);
		vImage_Buffer src = {
			.data = CVPixelBufferGetBaseAddress(pb),
			.height = (vImagePixelCount)h,
			.width = (vImagePixelCount)w,
			.rowBytes = CVPixelBufferGetBytesPerRow(pb),
		};
		vImage_Buffer out = {.data = dst, .height = (vImagePixelCount)h, .width = (vImagePixelCount)w, .rowBytes = (size_t)w * 4};
		// BGRA to RGBA
		const uint8_t order[4] = {2, 1, 0, 3};
		if (vImagePermuteChannels_ARGB8888(&src, &out, order, kvImageNoFlags) != kvImageNoError) rc = BB_LIVE_FAILED;
		CVPixelBufferUnlockBaseAddress(pb, kCVPixelBufferLock_ReadOnly);
		*seq = n;
	}
	CVPixelBufferRelease(pb);
	return rc;
}

void bb_live_stop(void) {
	pthread_mutex_lock(&live_mu);
	id stream = live_stream;
	live_stream = nil;
	live_output = nil;
	if (live_latest) {
		CVPixelBufferRelease(live_latest);
		live_latest = NULL;
	}
	live_seq = 0;
	pthread_mutex_unlock(&live_mu);
	if (stream) {
		if (@available(macOS 12.3, *)) {
			dispatch_semaphore_t done = dispatch_semaphore_create(0);
			[(SCStream *)stream stopCaptureWithCompletionHandler:^(NSError *e) {
				dispatch_semaphore_signal(done);
			}];
			dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC));
		}
	}
}
