//go:build darwin && arm64 && cgo

#import <AppKit/AppKit.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#include <stdlib.h>
#include "_cgo_export.h"
#include "window_darwin.h"

static NSString *const reopenNotification = @"ai.yungor.keydock-connect.reopen";

@interface KDWindowController : NSObject <NSApplicationDelegate, NSWindowDelegate, NSTableViewDataSource, NSTableViewDelegate>
@property NSWindow *window;
@property NSStatusItem *statusItem;
@property NSTextField *server;
@property NSSecureTextField *deviceKey;
@property NSTextField *identity;
@property NSTextField *pairingStatus;
@property NSTextField *connectionGuidance;
@property NSTextField *connectionNotice;
@property NSView *modelCard;
@property NSView *modelContent;
@property NSButton *modelDisclosure;
@property NSTextField *modelSummary;
@property NSStackView *modelControls;
@property NSPopUpButton *modelPicker;
@property NSButton *refreshModelsButton;
@property NSButton *saveModelButton;
@property NSButton *modelCheckOpenButton;
@property NSWindow *modelCheckWindow;
@property NSButton *modelCheckCloseButton;
@property NSTableView *modelCheckTable;
@property NSButton *modelCheckButton;
@property NSArray<NSDictionary *> *modelChecks;
@property NSTextField *modelCheckCatalogNotice;
@property NSTextField *modelCheckDetail;
@property NSTextField *modelCheckNotice;
@property NSDateFormatter *modelCheckTimeFormat;
@property NSISO8601DateFormatter *modelCheckTimeParser;
@property BOOL modelChecksRunning;
@property BOOL modelChecksStopping;
@property BOOL modelChecksAvailable;
@property NSTextField *modelDetails;
@property NSTextField *modelNotice;
@property NSString *assignedModel;
@property NSString *activeModel;
@property NSString *pendingModel;
@property NSArray<NSDictionary *> *modelOptions;
@property NSString *modelOptionsError;
@property unsigned long long modelEnrollment;
@property NSInteger modelRefreshes;
@property NSTextField *proxyTitle;
@property NSTextField *proxyStatus;
@property NSTextField *proxyUpdated;
@property NSTextField *proxyNotice;
@property NSTextField *accessNotice;
@property NSView *checkContent;
@property NSButton *checkDisclosure;
@property NSTextField *checkSummary;
@property NSMutableDictionary<NSNumber *, NSString *> *checkOutcomes;
@property NSTextField *toolsNotice;
@property NSTextField *operationNotice;
@property NSTextField *hint;
@property NSView *troubleshooting;
@property NSArray<NSTextField *> *checkStatus;
@property NSArray<NSTextField *> *checkDetails;
@property NSButton *connectButton;
@property NSButton *accessCheckButton;
@property NSButton *networkCheckButton;
@property NSPopUpButton *proxyModePicker;
@property NSButton *proxyButton;
@property NSPopUpButton *moreActions;
@property NSMenuItem *softwareItem;
@property NSMenuItem *updateItem;
@property NSMenuItem *codexFolderItem;
@property NSMenuItem *exportItem;
@property NSMenuItem *restoreItem;
@property NSMenuItem *resetCodexLoginItem;
@property int proxyMode;
@property BOOL busy;
@property BOOL quitting;
@property BOOL installingUpdate;
@property BOOL restorable;
@property int currentAction;
@property BOOL paired;
@property BOOL subscription;
@property BOOL networkChecking;
@end

static KDWindowController *ui;
static NSString *str(const char *buffer) {
    return buffer ? ([NSString stringWithUTF8String:buffer] ?: @"") : @"";
}

static NSTextField *label(NSString *text, CGFloat size, NSFontWeight weight, NSColor *color) {
    NSTextField *field = [NSTextField labelWithString:text];
    field.font = [NSFont systemFontOfSize:size weight:weight];
    field.textColor = color;
    return field;
}

static void singleLine(NSTextField *field) {
    field.lineBreakMode = NSLineBreakByTruncatingTail;
    [field setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow
                                    forOrientation:NSLayoutConstraintOrientationHorizontal];
}

static NSTextField *wrappedLabel(NSString *text, CGFloat size, NSColor *color) {
    NSTextField *field = [NSTextField wrappingLabelWithString:text];
    field.font = [NSFont systemFontOfSize:size];
    field.textColor = color;
    [field setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow
                                    forOrientation:NSLayoutConstraintOrientationHorizontal];
    return field;
}

static void setText(NSTextField *field, NSString *text) {
    field.stringValue = text;
    field.toolTip = text.length ? text : nil;
}

static NSStackView *stack(NSArray<NSView *> *views, NSUserInterfaceLayoutOrientation orientation, CGFloat spacing) {
    NSStackView *result = [NSStackView stackViewWithViews:views];
    result.orientation = orientation;
    result.alignment = orientation == NSUserInterfaceLayoutOrientationVertical ? NSLayoutAttributeLeading : NSLayoutAttributeCenterY;
    result.spacing = spacing;
    return result;
}

static NSColor *appearanceColor(NSUInteger light, NSUInteger dark, NSColor *accessible) {
    return [NSColor colorWithName:nil dynamicProvider:^NSColor *(NSAppearance *appearance) {
        if ([appearance.name containsString:@"HighContrast"]) return accessible;
        NSString *style = [appearance bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]];
        NSUInteger rgb = [style isEqualToString:NSAppearanceNameDarkAqua] ? dark : light;
        return [NSColor colorWithSRGBRed:((rgb >> 16) & 0xff) / 255.0 green:((rgb >> 8) & 0xff) / 255.0
                                  blue:(rgb & 0xff) / 255.0 alpha:1];
    }];
}

static NSColor *ink(void) { return appearanceColor(0x193137, 0xe6f1f2, NSColor.labelColor); }
static NSColor *muted(void) { return appearanceColor(0x4b626c, 0xb6cacf, NSColor.secondaryLabelColor); }
static NSColor *accent(void) { return appearanceColor(0x00666f, 0x71d2d5, NSColor.labelColor); }
static NSColor *success(void) { return appearanceColor(0x0f664d, 0x82d9b0, NSColor.systemGreenColor); }
static NSColor *danger(void) { return appearanceColor(0xa83034, 0xff9599, NSColor.systemRedColor); }

@interface KDSurface : NSView
@property NSColor *fill;
@property CGFloat cornerRadius;
@end

@implementation KDSurface
- (BOOL)isFlipped { return YES; }
- (void)drawRect:(NSRect)dirty {
    [self.fill setFill];
    if (self.cornerRadius > 0) {
        [[NSBezierPath bezierPathWithRoundedRect:self.bounds xRadius:self.cornerRadius yRadius:self.cornerRadius] fill];
    } else {
        NSRectFill(NSIntersectionRect(dirty, self.bounds));
    }
}
- (void)viewDidChangeEffectiveAppearance {
    [super viewDidChangeEffectiveAppearance];
    self.needsDisplay = YES;
}
@end

static void pin(NSView *view, NSView *parent, NSEdgeInsets insets) {
    view.translatesAutoresizingMaskIntoConstraints = NO;
    [parent addSubview:view];
    [NSLayoutConstraint activateConstraints:@[
        [view.leadingAnchor constraintEqualToAnchor:parent.leadingAnchor constant:insets.left],
        [view.trailingAnchor constraintEqualToAnchor:parent.trailingAnchor constant:-insets.right],
        [view.topAnchor constraintEqualToAnchor:parent.topAnchor constant:insets.top],
        [view.bottomAnchor constraintEqualToAnchor:parent.bottomAnchor constant:-insets.bottom]
    ]];
}

static KDSurface *surface(NSView *content, NSColor *color, NSEdgeInsets insets) {
    KDSurface *view = [KDSurface new];
    view.fill = color;
    if (content) pin(content, view, insets);
    return view;
}

static NSStackView *column(NSArray<NSView *> *views, CGFloat spacing) {
    NSStackView *result = stack(views, NSUserInterfaceLayoutOrientationVertical, spacing);
    result.detachesHiddenViews = NO;
    for (NSView *view in views) {
        [view.widthAnchor constraintEqualToAnchor:result.widthAnchor].active = YES;
    }
    return result;
}

static NSTextField *heading(NSString *text) { return label(text, 16, NSFontWeightSemibold, ink()); }

static NSGridView *rows(NSArray<NSView *> *views, CGFloat spacing) {
    NSMutableArray<NSArray<NSView *> *> *cells = [NSMutableArray new];
    for (NSView *view in views) [cells addObject:@[view]];
    NSGridView *result = [NSGridView gridViewWithViews:cells];
    [result columnAtIndex:0].xPlacement = NSGridCellPlacementFill;
    result.rowAlignment = NSGridRowAlignmentNone;
    result.rowSpacing = spacing;
    return result;
}

static NSGridRow *gridRow(NSView *view) {
    NSGridView *grid = (NSGridView *)view.superview;
    return [grid cellForView:view].row;
}

static BOOL showRow(NSView *view, BOOL show) {
    NSGridRow *row = gridRow(view);
    if (row.hidden == !show) return NO;
    row.hidden = !show;
    return YES;
}

static NSArray<NSString *> *checkDescriptions(void) {
    return @[@"从服务器获取设备配置", @"核对本机 Codex 配置", @"发送模型测试请求",
             @"测试设备分配的 SS 节点", @"检测 www.google.com", @"比较当前出口与 KeyDock IPv4"];
}

static NSGridView *checkGrid(NSArray<NSArray<NSView *> *> *checks, NSUInteger start, NSUInteger end) {
    NSGridView *grid = [NSGridView gridViewWithViews:[checks subarrayWithRange:NSMakeRange(start, end - start)]];
    grid.columnSpacing = 10;
    grid.rowSpacing = 4;
    [grid columnAtIndex:0].width = 86;
    [grid columnAtIndex:1].width = 60;
    [grid columnAtIndex:2].xPlacement = NSGridCellPlacementFill;
    grid.rowAlignment = NSGridRowAlignmentNone;
    grid.yPlacement = NSGridCellPlacementCenter;
    return grid;
}

@implementation KDWindowController

- (NSButton *)button:(NSString *)title action:(SEL)action {
    NSButton *button = [NSButton buttonWithTitle:title target:self action:action];
    button.bezelStyle = NSBezelStyleRounded;
    return button;
}

- (NSMenuItem *)addTool:(NSString *)title action:(SEL)action toMenu:(NSMenu *)menu {
    NSMenuItem *item = [menu addItemWithTitle:title action:action keyEquivalent:@""];
    item.target = self;
    return item;
}

- (void)installMenu {
    NSMenu *bar = [NSMenu new];
    NSMenuItem *appItem = [NSMenuItem new];
    [bar addItem:appItem];
    appItem.submenu = [[NSMenu alloc] initWithTitle:@"KeyDock Connect"];
    [appItem.submenu addItemWithTitle:@"退出 KeyDock Connect" action:@selector(terminate:) keyEquivalent:@"q"];

    NSMenuItem *editItem = [NSMenuItem new];
    [bar addItem:editItem];
    editItem.submenu = [[NSMenu alloc] initWithTitle:@"编辑"];
    [editItem.submenu addItemWithTitle:@"剪切" action:@selector(cut:) keyEquivalent:@"x"];
    [editItem.submenu addItemWithTitle:@"复制" action:@selector(copy:) keyEquivalent:@"c"];
    [editItem.submenu addItemWithTitle:@"粘贴" action:@selector(paste:) keyEquivalent:@"v"];
    [editItem.submenu addItemWithTitle:@"全选" action:@selector(selectAll:) keyEquivalent:@"a"];
    NSApp.mainMenu = bar;

    self.statusItem = [NSStatusBar.systemStatusBar statusItemWithLength:NSVariableStatusItemLength];
    NSStatusBarButton *statusButton = self.statusItem.button;
    NSImage *keyIcon = [NSImage imageWithSystemSymbolName:@"key.fill" accessibilityDescription:@"KeyDock Connect"];
    if (keyIcon) {
        keyIcon.template = YES;
        statusButton.image = keyIcon;
        statusButton.imagePosition = NSImageOnly;
    } else {
        statusButton.title = @"KeyDock";
    }
    statusButton.toolTip = @"KeyDock Connect";
    statusButton.accessibilityLabel = @"KeyDock Connect";

    NSMenu *statusMenu = [NSMenu new];
    NSMenuItem *show = [statusMenu addItemWithTitle:@"打开 KeyDock Connect"
                                            action:@selector(openFromStatusItem:) keyEquivalent:@""];
    show.target = self;
    [statusMenu addItem:NSMenuItem.separatorItem];
    NSMenuItem *quit = [statusMenu addItemWithTitle:@"退出接入助手" action:@selector(terminate:) keyEquivalent:@""];
    quit.target = NSApp;
    self.statusItem.menu = statusMenu;
}

- (void)openFromStatusItem:(NSMenuItem *)sender {
    [self reveal];
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    [self installMenu];
    self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 700, 600)
                                              styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                                                        NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable
                                                backing:NSBackingStoreBuffered defer:NO];
    NSString *version = [NSBundle.mainBundle objectForInfoDictionaryKey:@"CFBundleShortVersionString"];
    self.window.title = version.length ? [@"KeyDock Connect v" stringByAppendingString:version] : @"KeyDock Connect";
    self.window.contentMinSize = NSMakeSize(540, 490);
    self.window.delegate = self;
    self.window.releasedWhenClosed = NO;

    NSColor *primary = ink(), *secondary = muted();
    NSColor *page = appearanceColor(0xf0f4f5, 0x192124, NSColor.windowBackgroundColor);
    NSColor *card = appearanceColor(0xffffff, 0x252e31, NSColor.controlBackgroundColor);
    NSColor *teal = appearanceColor(0xdef1ef, 0x21403e, NSColor.controlBackgroundColor);
    NSColor *proxyFill = appearanceColor(0xe5f1f4, 0x233c41, NSColor.controlBackgroundColor);
    NSColor *badge = appearanceColor(0xf0f5f6, 0x314247, NSColor.windowBackgroundColor);
    NSColor *warning = appearanceColor(0xfff6e0, 0x3e3625, NSColor.controlBackgroundColor);

    NSImage *appIcon = [NSImage imageNamed:NSImageNameApplicationIcon];
    NSImageView *icon = [NSImageView imageViewWithImage:appIcon];
    icon.imageScaling = NSImageScaleProportionallyUpOrDown;
    [icon setAccessibilityElement:NO];
    [icon.widthAnchor constraintEqualToConstant:44].active = YES;
    [icon.heightAnchor constraintEqualToConstant:44].active = YES;
    NSTextField *title = label(@"KeyDock Connect", 23, NSFontWeightSemibold, primary);
    self.identity = label(@"", 13, NSFontWeightRegular, secondary);
    self.identity.accessibilityIdentifier = @"keydock.device-identity";
    singleLine(self.identity);
    self.identity.hidden = YES;
    NSStackView *headerTitle = stack(@[title, self.identity], NSUserInterfaceLayoutOrientationVertical, 2);
    self.pairingStatus = label(@"正在读取设备授权…", 13, NSFontWeightMedium, secondary);
    KDSurface *header = surface(stack(@[icon, headerTitle, [NSView new], self.pairingStatus],
                                     NSUserInterfaceLayoutOrientationHorizontal, 12), teal, NSEdgeInsetsMake(10, 22, 10, 22));

    self.server = [NSTextField textFieldWithString:@""];
    self.server.placeholderString = @"https://keydock.example.com";
    self.server.bezelStyle = NSTextFieldSquareBezel;
    self.server.accessibilityLabel = @"服务器地址";
    self.server.accessibilityIdentifier = @"keydock.server";
    self.deviceKey = [NSSecureTextField new];
    self.deviceKey.placeholderString = @"输入设备密钥";
    self.deviceKey.bezelStyle = NSTextFieldSquareBezel;
    self.deviceKey.accessibilityLabel = @"设备密钥（Device Key）";
    for (NSTextField *input in @[self.server, self.deviceKey]) {
        input.font = [NSFont systemFontOfSize:13];
        [input setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow forOrientation:NSLayoutConstraintOrientationHorizontal];
        [input.heightAnchor constraintEqualToConstant:32].active = YES;
    }
    self.connectButton = [self button:@"连接并测试" action:@selector(connect:)];
    self.connectButton.keyEquivalent = @"\r";
    self.window.defaultButtonCell = self.connectButton.cell;
    [self.connectButton.widthAnchor constraintEqualToConstant:110].active = YES;
    NSStackView *serverField = column(@[label(@"服务器地址", 13, NSFontWeightRegular, secondary), self.server], 4);
    NSStackView *keyField = column(@[label(@"设备密钥（Device Key）", 13, NSFontWeightRegular, secondary), self.deviceKey], 4);
    NSStackView *form = stack(@[serverField, keyField, self.connectButton], NSUserInterfaceLayoutOrientationHorizontal, 10);
    form.distribution = NSStackViewDistributionFill;
    form.alignment = NSLayoutAttributeBottom;
    [serverField.widthAnchor constraintEqualToAnchor:keyField.widthAnchor].active = YES;
    self.connectionGuidance = wrappedLabel(@"请输入管理员提供的服务器地址和设备密钥。", 13, secondary);
    self.connectionNotice = wrappedLabel(@"", 13, secondary);
    self.connectionNotice.accessibilityIdentifier = @"keydock.connection-notice";
    NSEdgeInsets sectionInsets = NSEdgeInsetsMake(13, 18, 14, 18);
    KDSurface *connection = surface(rows(@[heading(@"设备接入"), self.connectionGuidance, form, self.connectionNotice], 7),
                                    card, sectionInsets);
    connection.cornerRadius = 10;
    showRow(self.connectionNotice, NO);

    self.accessCheckButton = [self button:@"重新检查接入" action:@selector(recheckAccess:)];
    self.accessCheckButton.toolTip = @"使用已保存的设备授权检查 Codex 配置、模型和代理节点";
    self.accessCheckButton.accessibilityIdentifier = @"keydock.recheck-access";
    self.checkSummary = label(@"尚未检查", 13, NSFontWeightRegular, secondary);
    self.checkDisclosure = [self button:@"查看详情" action:@selector(toggleChecks:)];
    self.checkDisclosure.accessibilityIdentifier = @"keydock.check-details";
    self.checkOutcomes = [NSMutableDictionary new];
    NSStackView *checkHeader = stack(@[heading(@"连接检查"), self.checkSummary, [NSView new], self.checkDisclosure],
                                     NSUserInterfaceLayoutOrientationHorizontal, 8);
    self.accessNotice = wrappedLabel(@"", 13, secondary);
    self.accessNotice.accessibilityIdentifier = @"keydock.access-notice";

    self.modelPicker = [[NSPopUpButton alloc] initWithFrame:NSZeroRect pullsDown:NO];
    self.modelPicker.accessibilityLabel = @"本机默认模型";
    self.modelPicker.accessibilityIdentifier = @"keydock.model-picker";
    self.modelPicker.target = self;
    self.modelPicker.action = @selector(modelChanged:);
    self.modelPicker.cell.lineBreakMode = NSLineBreakByTruncatingTail;
    [self.modelPicker setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow
                                               forOrientation:NSLayoutConstraintOrientationHorizontal];
    [self.modelPicker.widthAnchor constraintGreaterThanOrEqualToConstant:140].active = YES;
    self.refreshModelsButton = [self button:@"刷新列表" action:@selector(refreshModels:)];
    self.refreshModelsButton.accessibilityIdentifier = @"keydock.refresh-models";
    self.refreshModelsButton.toolTip = @"重新读取 KeyDock 网关公布的模型";
    self.saveModelButton = [self button:@"保存模型" action:@selector(saveModel:)];
    self.saveModelButton.accessibilityIdentifier = @"keydock.save-model";
    self.saveModelButton.toolTip = @"将选中的模型保存为本机 Codex 的默认模型";
    self.modelCheckOpenButton = [self button:@"模型检测…" action:@selector(openModelChecks:)];
    self.modelCheckOpenButton.accessibilityIdentifier = @"keydock.model-check-open";
    self.modelControls = stack(@[self.modelPicker, [NSView new], self.refreshModelsButton, self.saveModelButton, self.modelCheckOpenButton],
                               NSUserInterfaceLayoutOrientationHorizontal, 8);
    self.modelControls.distribution = NSStackViewDistributionFill;
    self.modelDetails = wrappedLabel(@"", 12, secondary);
    self.modelDetails.accessibilityIdentifier = @"keydock.model-details";
    self.modelNotice = wrappedLabel(@"", 13, secondary);
    self.modelNotice.accessibilityIdentifier = @"keydock.model-notice";
    self.modelSummary = label(@"待核对", 13, NSFontWeightRegular, secondary);
    singleLine(self.modelSummary);
    self.modelDisclosure = [self button:@"查看模型" action:@selector(toggleModel:)];
    self.modelDisclosure.accessibilityIdentifier = @"keydock.model-details-toggle";
    NSStackView *modelHeader = stack(@[heading(@"本机默认模型"), self.modelSummary, [NSView new], self.modelDisclosure],
                                     NSUserInterfaceLayoutOrientationHorizontal, 8);
    [self buildModelCheckWindow];
    self.modelContent = rows(@[self.modelControls, self.modelDetails, self.modelNotice], 7);
    KDSurface *modelCard = surface(rows(@[modelHeader, self.modelContent], 7), card, sectionInsets);
    modelCard.cornerRadius = 10;
    self.modelCard = modelCard;
    showRow(self.modelContent, NO);
    showRow(self.modelNotice, NO);

    NSMutableArray<NSArray<NSView *> *> *results = [NSMutableArray new];
    NSMutableArray<NSTextField *> *statuses = [NSMutableArray new];
    NSMutableArray<NSTextField *> *details = [NSMutableArray new];
    NSArray<NSString *> *stages = @[@"设备授权", @"Codex 配置", @"模型连通", @"代理连通", @"Google 连通", @"出口 IPv4"];
    NSArray<NSString *> *descriptions = checkDescriptions();
    for (NSUInteger row = 0; row < stages.count; row++) {
        NSTextField *status = label(@"待检查", 12, NSFontWeightMedium, secondary);
        status.alignment = NSTextAlignmentCenter;
        KDSurface *statusBadge = surface(status, badge, NSEdgeInsetsMake(3, 0, 3, 0));
        [statusBadge.widthAnchor constraintEqualToConstant:60].active = YES;
        NSTextField *detail = wrappedLabel(descriptions[row], 13, secondary);
        [statuses addObject:status];
        [details addObject:detail];
        [results addObject:@[label(stages[row], 13, NSFontWeightRegular, primary), statusBadge, detail]];
    }
    self.checkStatus = statuses;
    self.checkDetails = details;
    NSTextField *accessHeading = label(@"设备接入检测", 13, NSFontWeightSemibold, primary);
    NSStackView *accessHeader = stack(@[accessHeading, [NSView new], self.accessCheckButton],
                                      NSUserInterfaceLayoutOrientationHorizontal, 8);
    self.hint = wrappedLabel(@"", 13, primary);
    NSTextField *troubleshootingTitle = label(@"代理故障排查", 13, NSFontWeightSemibold, primary);
    KDSurface *troubleshooting = surface(column(@[troubleshootingTitle, self.hint], 4), warning, NSEdgeInsetsMake(7, 10, 8, 10));
    troubleshooting.cornerRadius = 6;
    self.troubleshooting = troubleshooting;
    self.networkCheckButton = [self button:@"重新检测网络" action:@selector(recheckNetwork:)];
    self.networkCheckButton.toolTip = @"通过当前网络重新检测 Google 和出口 IPv4";
    NSTextField *networkHeading = label(@"网络访问检测", 13, NSFontWeightSemibold, primary);
    NSStackView *networkHeader = stack(@[networkHeading, [NSView new], self.networkCheckButton],
                                      NSUserInterfaceLayoutOrientationHorizontal, 8);
    KDSurface *divider = surface(nil, badge, NSEdgeInsetsMake(0, 0, 0, 0));
    [divider.heightAnchor constraintEqualToConstant:1].active = YES;
    self.checkContent = rows(@[accessHeader, self.accessNotice, checkGrid(results, KD_CHECK_DEVICE, KD_CHECK_GOOGLE),
                              troubleshooting, divider, networkHeader, checkGrid(results, KD_CHECK_GOOGLE, stages.count)], 7);
    KDSurface *checkCard = surface(rows(@[checkHeader, self.checkContent], 7), card, sectionInsets);
    checkCard.cornerRadius = 10;
    showRow(self.checkContent, NO);
    showRow(self.accessNotice, NO);
    showRow(troubleshooting, NO);

    self.proxyTitle = label(@"未启用", 13, NSFontWeightSemibold, secondary);
    NSStackView *proxyHeader = stack(@[heading(@"网络代理"), [NSView new], self.proxyTitle],
                                     NSUserInterfaceLayoutOrientationHorizontal, 8);
    self.proxyModePicker = [[NSPopUpButton alloc] initWithFrame:NSZeroRect pullsDown:NO];
    [self.proxyModePicker addItemsWithTitles:@[@"系统代理", @"TUN（虚拟网卡）"]];
    [self.proxyModePicker itemAtIndex:0].tag = KD_PROXY_SYSTEM;
    [self.proxyModePicker itemAtIndex:1].tag = KD_PROXY_TUN;
    self.proxyModePicker.accessibilityLabel = @"代理模式";
    self.proxyModePicker.target = self;
    self.proxyModePicker.action = @selector(proxyModeChanged:);
    [self.proxyModePicker.widthAnchor constraintGreaterThanOrEqualToConstant:126].active = YES;
    self.proxyButton = [self button:@"启用系统代理" action:@selector(toggleProxy:)];
    self.proxyStatus = wrappedLabel(@"", 13, primary);
    self.proxyUpdated = wrappedLabel(@"", 12, secondary);
    self.proxyNotice = wrappedLabel(@"", 13, secondary);
    self.proxyNotice.accessibilityIdentifier = @"keydock.proxy-notice";
    NSStackView *proxyControls = stack(@[label(@"代理模式", 13, NSFontWeightRegular, secondary), self.proxyModePicker,
                                        [NSView new], self.proxyButton], NSUserInterfaceLayoutOrientationHorizontal, 8);
    KDSurface *proxyCard = surface(rows(@[proxyHeader, proxyControls, self.proxyStatus,
                                         self.proxyUpdated, self.proxyNotice], 5), proxyFill, sectionInsets);
    proxyCard.cornerRadius = 10;
    showRow(self.proxyUpdated, NO);
    showRow(self.proxyNotice, NO);

    NSGridView *body = rows(@[connection, proxyCard, self.modelCard, checkCard], 10);
    showRow(self.modelCard, NO);
    KDSurface *document = surface(body, page, NSEdgeInsetsMake(12, 16, 12, 16));
    NSScrollView *scroll = [NSScrollView new];
    scroll.drawsBackground = NO;
    scroll.hasVerticalScroller = YES;
    scroll.autohidesScrollers = YES;
    scroll.scrollerStyle = NSScrollerStyleOverlay;
    scroll.documentView = document;
    document.translatesAutoresizingMaskIntoConstraints = NO;
    [NSLayoutConstraint activateConstraints:@[
        [document.topAnchor constraintEqualToAnchor:scroll.contentView.topAnchor],
        [document.leadingAnchor constraintEqualToAnchor:scroll.contentView.leadingAnchor],
        [document.widthAnchor constraintEqualToAnchor:scroll.contentView.widthAnchor]
    ]];

    self.toolsNotice = wrappedLabel(@"", 13, secondary);
    self.toolsNotice.maximumNumberOfLines = 3;
    self.toolsNotice.lineBreakMode = NSLineBreakByTruncatingTail;
    self.toolsNotice.accessibilityIdentifier = @"keydock.notice";
    NSPopUpButton *more = [[NSPopUpButton alloc] initWithFrame:NSZeroRect pullsDown:YES];
    self.moreActions = more;
    [more addItemWithTitle:@"更多操作"];
    more.accessibilityLabel = @"更多操作";
    more.accessibilityIdentifier = @"keydock.more-actions";
    more.menu.autoenablesItems = NO;
    self.softwareItem = [self addTool:@"软件下载" action:@selector(openSoftware:) toMenu:more.menu];
    self.updateItem = [self addTool:@"检查更新" action:@selector(checkUpdate:) toMenu:more.menu];
    [more.menu addItem:NSMenuItem.separatorItem];
    self.codexFolderItem = [self addTool:@"打开 Codex 配置文件夹" action:@selector(openCodexConfigFolder:) toMenu:more.menu];
    self.exportItem = [self addTool:@"导出诊断日志" action:@selector(exportLog:) toMenu:more.menu];
    [more.menu addItem:NSMenuItem.separatorItem];
    self.restoreItem = [self addTool:@"恢复原 Codex 配置" action:@selector(restore:) toMenu:more.menu];
    self.resetCodexLoginItem = [self addTool:@"重置 Codex 登录…" action:@selector(resetCodexLogin:) toMenu:more.menu];
    [more.menu addItem:NSMenuItem.separatorItem];
    NSMenuItem *quit = [more.menu addItemWithTitle:@"退出接入助手" action:@selector(terminate:) keyEquivalent:@""];
    quit.target = NSApp;
    NSTextField *menuBarHint = label(@"关闭窗口后可从菜单栏打开", 12, NSFontWeightRegular, secondary);
    singleLine(menuBarHint);
    NSStackView *tools = stack(@[menuBarHint, [NSView new], more],
                               NSUserInterfaceLayoutOrientationHorizontal, 8);
    KDSurface *footer = surface(rows(@[self.toolsNotice, tools], 5), card, NSEdgeInsetsMake(7, 20, 7, 16));
    showRow(self.toolsNotice, NO);

    KDSurface *root = surface(nil, page, NSEdgeInsetsMake(0, 0, 0, 0));
    self.window.contentView = root;
    for (NSView *view in @[header, scroll, footer]) {
        view.translatesAutoresizingMaskIntoConstraints = NO;
        [root addSubview:view];
        [view.leadingAnchor constraintEqualToAnchor:root.leadingAnchor].active = YES;
        [view.trailingAnchor constraintEqualToAnchor:root.trailingAnchor].active = YES;
    }
    [NSLayoutConstraint activateConstraints:@[
        [header.topAnchor constraintEqualToAnchor:root.topAnchor],
        [scroll.topAnchor constraintEqualToAnchor:header.bottomAnchor],
        [scroll.bottomAnchor constraintEqualToAnchor:footer.topAnchor],
        [footer.bottomAnchor constraintEqualToAnchor:root.bottomAnchor]
    ]];

    self.window.autorecalculatesKeyViewLoop = NO;
    [self updateKeyViewLoop];

    self.busy = YES;
    [self updateButtons];
    [self.window center];
    [self reveal];
    [[NSDistributedNotificationCenter defaultCenter] addObserver:self selector:@selector(reopen:)
                                                           name:reopenNotification object:nil
                                             suspensionBehavior:NSNotificationSuspensionBehaviorDeliverImmediately];
    [NSTimer scheduledTimerWithTimeInterval:3 target:self selector:@selector(pollProxy:) userInfo:nil repeats:YES];
    kdMacReady();
}

- (void)buildModelCheckWindow {
    self.modelCheckWindow = [[NSPanel alloc] initWithContentRect:NSMakeRect(0, 0, 504, 370)
                                                      styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable
                                                        backing:NSBackingStoreBuffered defer:NO];
    self.modelCheckWindow.title = @"模型检测";
    self.modelCheckWindow.delegate = self;
    self.modelCheckWindow.releasedWhenClosed = NO;
    self.modelCheckCloseButton = [self button:@"关闭" action:@selector(closeModelChecks:)];
    self.modelCheckCloseButton.accessibilityIdentifier = @"keydock.model-check-close";
    self.modelCheckCloseButton.keyEquivalent = @"\e";
    self.modelCheckButton = [self button:@"检测全部" action:@selector(toggleModelChecks:)];
    self.modelCheckButton.accessibilityIdentifier = @"keydock.model-check-run";
    self.modelCheckButton.toolTip = @"用当前设备授权依次测试可进行文本检测的模型";
    NSTextField *help = wrappedLabel(@"检测当前服务器的 Responses 文本调用。无法检测的模型会跳过，其余检测消耗少量用量。", 12, muted());

    self.modelChecks = @[];
    self.modelCheckTimeParser = [NSISO8601DateFormatter new];
    self.modelCheckTimeFormat = [NSDateFormatter new];
    self.modelCheckTimeFormat.locale = [[NSLocale alloc] initWithLocaleIdentifier:@"en_US_POSIX"];
    self.modelCheckTimeFormat.dateFormat = @"MM-dd HH:mm:ss";
    self.modelCheckTable = [NSTableView new];
    self.modelCheckTable.dataSource = self;
    self.modelCheckTable.delegate = self;
    self.modelCheckTable.accessibilityIdentifier = @"keydock.model-check-table";
    self.modelCheckTable.accessibilityLabel = @"当前服务器模型检测结果";
    self.modelCheckTable.usesAlternatingRowBackgroundColors = YES;
    self.modelCheckTable.allowsColumnReordering = NO;
    self.modelCheckTable.columnAutoresizingStyle = NSTableViewFirstColumnOnlyAutoresizingStyle;
    NSArray<NSString *> *keys = @[@"model", @"status", @"time"];
    NSArray<NSString *> *titles = @[@"模型", @"状态", @"检测时间"];
    NSArray<NSNumber *> *widths = @[@204, @114, @116];
    for (NSUInteger index = 0; index < keys.count; index++) {
        NSTableColumn *column = [[NSTableColumn alloc] initWithIdentifier:keys[index]];
        column.title = titles[index];
        column.width = widths[index].doubleValue;
        column.minWidth = index == 0 ? 100 : column.width;
        column.resizingMask = index == 0 ? NSTableColumnAutoresizingMask : NSTableColumnNoResizing;
        [self.modelCheckTable addTableColumn:column];
    }

    NSScrollView *list = [NSScrollView new];
    list.borderType = NSBezelBorder;
    list.hasVerticalScroller = YES;
    list.autohidesScrollers = YES;
    list.documentView = self.modelCheckTable;
    [list.heightAnchor constraintGreaterThanOrEqualToConstant:170].active = YES;
    self.modelCheckCatalogNotice = wrappedLabel(@"", 12, muted());
    self.modelCheckDetail = wrappedLabel(@"", 12, muted());
    self.modelCheckNotice = wrappedLabel(@"", 12, muted());
    NSStackView *actions = stack(@[[NSView new], self.modelCheckCloseButton, self.modelCheckButton],
                                 NSUserInterfaceLayoutOrientationHorizontal, 8);
    NSGridView *panel = rows(@[heading(@"模型检测"), help, self.modelCheckCatalogNotice, list,
                              self.modelCheckDetail, self.modelCheckNotice, actions], 9);
    self.modelCheckWindow.contentView = surface(panel, NSColor.windowBackgroundColor, NSEdgeInsetsMake(20, 20, 17, 20));
    showRow(self.modelCheckCatalogNotice, NO);
    showRow(self.modelCheckDetail, NO);
    showRow(self.modelCheckNotice, NO);
    self.modelCheckWindow.autorecalculatesKeyViewLoop = NO;
    self.modelCheckTable.nextKeyView = self.modelCheckCloseButton;
    self.modelCheckCloseButton.nextKeyView = self.modelCheckButton;
    self.modelCheckButton.nextKeyView = self.modelCheckTable;
}

- (void)openModelChecks:(id)sender {
    if (!self.modelCheckOpenButton.enabled || self.window.attachedSheet) return;
    [self.window beginSheet:self.modelCheckWindow completionHandler:^(__unused NSModalResponse response) {
        [self.window makeFirstResponder:self.modelCheckOpenButton];
    }];
    NSView *initialFocus = self.modelChecks.count > 0 ? self.modelCheckTable : self.modelCheckCloseButton;
    [self.modelCheckWindow makeFirstResponder:initialFocus];
}

- (void)closeModelChecks:(id)sender {
    if (self.window.attachedSheet != self.modelCheckWindow) return;
    [self stopModelChecks];
    [self.window endSheet:self.modelCheckWindow];
}

- (NSInteger)numberOfRowsInTableView:(NSTableView *)tableView {
    return self.modelChecks.count;
}

- (id)tableView:(NSTableView *)tableView objectValueForTableColumn:(NSTableColumn *)column row:(NSInteger)row {
    NSDictionary *check = self.modelChecks[row];
    if ([column.identifier isEqualToString:@"model"]) return check[@"Model"];
    if ([column.identifier isEqualToString:@"time"]) {
        NSString *time = check[@"CheckedAt"];
        NSDate *date = time.length && ![time hasPrefix:@"0001"] ? [self.modelCheckTimeParser dateFromString:time] : nil;
        return date ? [self.modelCheckTimeFormat stringFromDate:date] : @"";
    }
    NSString *status = check[@"Status"];
    if ([status isEqualToString:@"running"]) return @"检测中";
    if ([status isEqualToString:@"ok"]) return @"文本调用成功";
    if ([status isEqualToString:@"limited"]) return @"调用受限";
    if ([status isEqualToString:@"failed"]) return @"文本检测失败";
    if ([status isEqualToString:@"unsupported"]) return @"不支持文本检测";
    if ([status isEqualToString:@"hidden"]) return @"网关隐藏";
    if ([status isEqualToString:@"skipped"]) return @"已跳过";
    if ([status isEqualToString:@"undetermined"]) return @"文本能力待确认";
    return @"待验证";
}

- (void)tableViewSelectionDidChange:(NSNotification *)notification {
    [self renderModelCheckDetail];
}

- (void)renderModelCheckDetail {
    NSInteger row = self.modelCheckTable.selectedRow;
    NSString *detail = row >= 0 && (NSUInteger)row < self.modelChecks.count ? self.modelChecks[row][@"Message"] : @"";
    setText(self.modelCheckDetail, detail ?: @"");
    showRow(self.modelCheckDetail, detail.length > 0);
}

- (void)renderModelCheckButton {
    self.modelCheckButton.title = self.modelChecksRunning ? @"停止检测" : @"检测全部";
    self.modelCheckButton.enabled = self.modelChecksRunning ? !self.modelChecksStopping && !self.quitting :
        self.paired && !self.busy && !self.quitting && self.modelRefreshes == 0 && self.modelChecksAvailable;
}

- (void)stopModelChecks {
    if (!self.modelChecksRunning || self.modelChecksStopping) return;
    self.modelChecksStopping = YES;
    [self showNotice:@"正在停止检测…" failure:NO inField:self.modelCheckNotice];
    kdMacCancelModelChecks();
    [self renderModelCheckButton];
}

- (void)toggleModelChecks:(id)sender {
    if (!self.modelCheckButton.enabled) return;
    if (self.modelChecksRunning) {
        [self stopModelChecks];
        return;
    }
    self.modelChecksRunning = YES;
    self.busy = YES;
    [self showNotice:@"正在逐个检测模型的文本调用…" failure:NO inField:self.modelCheckNotice];
    kdMacCheckModels();
    [self updateButtons];
}

- (void)updateModelChecks:(NSArray<NSDictionary *> *)checks {
    if (![self.modelChecks isEqualToArray:checks]) {
        NSInteger row = self.modelCheckTable.selectedRow;
        NSString *selected = row >= 0 && (NSUInteger)row < self.modelChecks.count ? self.modelChecks[row][@"Model"] : nil;
        self.modelChecks = checks;
        [self.modelCheckTable reloadData];
        NSUInteger index = [[checks valueForKey:@"Model"] indexOfObject:selected ?: @""];
        if (index != NSNotFound) {
            [self.modelCheckTable selectRowIndexes:[NSIndexSet indexSetWithIndex:index] byExtendingSelection:NO];
        } else {
            [self.modelCheckTable deselectAll:nil];
        }
        [self renderModelCheckDetail];
    }
    [self renderModels];
}

- (void)reveal {
    if (!self.quitting) {
        if (NSApp.activationPolicy != NSApplicationActivationPolicyRegular) {
            [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        }
        if (self.window.miniaturized) [self.window deminiaturize:nil];
        [self.window makeKeyAndOrderFront:nil];
        [NSApp activateIgnoringOtherApps:YES];
    }
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)visible {
    [self reveal];
    return YES;
}

- (void)reopen:(NSNotification *)notification {
    dispatch_async(dispatch_get_main_queue(), ^{ [self reveal]; });
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
    if (sender == self.modelCheckWindow || self.window.attachedSheet == self.modelCheckWindow) {
        [self closeModelChecks:sender];
        return NO;
    }
    [self.window makeFirstResponder:nil];
    self.deviceKey.stringValue = @"";
    [sender orderOut:nil];
    if (self.statusItem.button) [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
    return NO;
}

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    if (!self.quitting) {
        self.quitting = YES;
        [self updateButtons];
        kdMacQuit(self.installingUpdate ? 1 : 0);
    }
    return NSTerminateLater;
}

- (void)updateButtons {
    BOOL idle = !self.busy && !self.quitting;
    self.connectButton.enabled = idle;
    self.accessCheckButton.enabled = idle && self.paired;
    self.networkCheckButton.enabled = !self.networkChecking && !self.quitting;
    self.server.enabled = idle;
    self.deviceKey.enabled = idle;
    self.softwareItem.enabled = idle;
    self.updateItem.enabled = idle;
    self.codexFolderItem.enabled = idle;
    self.exportItem.enabled = idle;
    self.restoreItem.enabled = idle && self.restorable;
    self.resetCodexLoginItem.enabled = idle;
    [self renderModels];
    [self renderProxy];
}

- (void)updateKeyViewLoop {
    // AppKit relinks the key views when a grid row shows its controls again.
    [self.window.contentView layoutSubtreeIfNeeded];
    NSMutableArray<NSView *> *controls = [NSMutableArray arrayWithArray:@[
        self.server, self.deviceKey, self.connectButton, self.proxyModePicker, self.proxyButton
    ]];
    if (!gridRow(self.modelCard).hidden) {
        [controls addObject:self.modelDisclosure];
        if (!gridRow(self.modelContent).hidden) {
            [controls addObjectsFromArray:@[self.modelPicker, self.refreshModelsButton, self.saveModelButton, self.modelCheckOpenButton]];
        }
    }
    [controls addObject:self.checkDisclosure];
    if (!gridRow(self.checkContent).hidden) {
        [controls addObjectsFromArray:@[self.accessCheckButton, self.networkCheckButton]];
    }
    [controls addObject:self.moreActions];
    for (NSUInteger index = 0; index < controls.count; index++) {
        controls[index].nextKeyView = controls[(index + 1) % controls.count];
    }
}

- (void)toggleModel:(id)sender {
    BOOL expanded = gridRow(self.modelContent).hidden;
    showRow(self.modelContent, expanded);
    self.modelDisclosure.title = expanded ? @"收起模型" : @"查看模型";
    [self updateKeyViewLoop];
}

- (void)toggleChecks:(id)sender {
    BOOL expanded = gridRow(self.checkContent).hidden;
    showRow(self.checkContent, expanded);
    self.checkDisclosure.title = expanded ? @"收起详情" : @"查看详情";
    [self updateKeyViewLoop];
}

- (void)renderCheckSummary {
    NSArray<NSString *> *outcomes = self.checkOutcomes.allValues;
    BOOL needsAttention = [outcomes containsObject:@"failed"] || [outcomes containsObject:@"warning"];
    NSString *text;
    NSColor *color = muted();
    if ([outcomes containsObject:@"running"]) {
        text = @"检查中…";
        color = accent();
    } else if (needsAttention) {
        text = @"有项目需处理";
        color = danger();
    } else if (outcomes.count == 0) {
        text = @"尚未检查";
    } else if (outcomes.count < self.checkStatus.count) {
        text = @"部分项目待检查";
    } else {
        text = @"检查完成";
        color = success();
    }
    setText(self.checkSummary, text);
    self.checkSummary.textColor = color;
}

- (void)updateModels:(NSArray<NSDictionary *> *)options active:(NSString *)active assigned:(NSString *)assigned
                error:(NSString *)error enrollment:(unsigned long long)enrollment {
    BOOL enrollmentChanged = self.modelEnrollment != enrollment;
    BOOL modelDetailsCollapsed = NO;
    if (enrollmentChanged) {
        self.modelEnrollment = enrollment;
        self.pendingModel = nil;
        [self stopModelChecks];
        [self showNotice:@"" failure:NO inField:self.modelCheckNotice];
        modelDetailsCollapsed = showRow(self.modelContent, NO);
        self.modelDisclosure.title = @"查看模型";
        [self showNotice:@"" failure:NO inField:self.modelNotice];
    }
    BOOL activeChanged = ![self.activeModel isEqualToString:active];
    BOOL assignmentChanged = ![self.assignedModel isEqualToString:assigned];
    BOOL listChanged = ![self.modelOptions isEqualToArray:options];
    self.modelOptions = options;
    self.activeModel = active;
    self.assignedModel = assigned;
    self.modelOptionsError = error;
    if (enrollmentChanged || activeChanged || assignmentChanged || listChanged) {
        [self.modelPicker removeAllItems];
        [self.modelPicker addItemWithTitle:options.count ? @"选择模型" : @"暂无可选模型"];
        for (NSDictionary *option in options) {
            [self.modelPicker addItemWithTitle:option[@"Label"]];
            self.modelPicker.lastItem.representedObject = option[@"ID"];
        }
        if (self.pendingModel && [self.modelPicker indexOfItemWithRepresentedObject:self.pendingModel] < 0) {
            self.pendingModel = nil;
        }
        NSInteger selectedIndex = [self.modelPicker indexOfItemWithRepresentedObject:self.pendingModel ?: active];
        if (selectedIndex < 0) selectedIndex = [self.modelPicker indexOfItemWithRepresentedObject:assigned];
        [self.modelPicker selectItemAtIndex:MAX(0, selectedIndex)];
    }
    [self renderModels];
    if (modelDetailsCollapsed) [self updateKeyViewLoop];
}

- (void)renderModels {
    NSString *selection = self.modelPicker.selectedItem.representedObject;
    BOOL idle = self.paired && !self.busy && !self.quitting;
    self.modelPicker.enabled = idle && self.modelOptions.count > 0;
    self.refreshModelsButton.enabled = idle && self.modelRefreshes == 0;
    self.saveModelButton.enabled = self.modelPicker.enabled && selection.length > 0;
    self.modelCheckOpenButton.enabled = self.paired && !self.quitting && (!self.busy || self.modelChecksRunning);
    self.modelPicker.toolTip = selection;
    NSString *listing = @"";
    if (self.modelRefreshes > 0) {
        listing = @"正在刷新网关模型列表…";
    } else if (self.modelOptionsError.length) {
        listing = self.modelOptionsError;
    } else if (self.modelChecks.count == 0) {
        listing = @"网关未返回模型清单，可刷新列表重试。";
    }
    setText(self.modelSummary, self.activeModel.length ? self.activeModel : @"待核对");
    setText(self.modelDetails, listing);
    [self showNotice:listing failure:self.modelOptionsError.length > 0 && self.modelRefreshes == 0 inField:self.modelCheckCatalogNotice];
    BOOL cardVisibilityChanged = showRow(self.modelCard, self.paired);
    showRow(self.modelDetails, listing.length > 0);
    showRow(self.modelNotice, self.paired && self.modelNotice.stringValue.length > 0);
    if (cardVisibilityChanged) [self updateKeyViewLoop];
    [self renderModelCheckButton];
}

- (void)modelChanged:(id)sender {
    self.pendingModel = self.modelPicker.selectedItem.representedObject;
    [self showNotice:@"" failure:NO inField:self.modelNotice];
    [self renderModels];
}

- (void)refreshModels:(id)sender {
    if (!self.refreshModelsButton.enabled) return;
    self.modelRefreshes += 1;
    [self renderModels];
    kdMacAction(KD_REFRESH_MODELS, NULL, NULL);
}

- (void)saveModel:(id)sender {
    if (!self.saveModelButton.enabled) return;
    NSString *model = self.modelPicker.selectedItem.representedObject;
    [self runAction:KD_SELECT_MODEL first:model second:nil progress:@"正在保存本机默认模型…" inField:self.modelNotice];
}

- (int)selectedProxyMode {
    return self.proxyModePicker.selectedTag == KD_PROXY_TUN ? KD_PROXY_TUN : KD_PROXY_SYSTEM;
}

- (void)renderProxy {
    int selected = [self selectedProxyMode];
    BOOL active = self.proxyMode != KD_PROXY_INACTIVE;
    BOOL idle = !self.busy && !self.quitting;
    self.proxyModePicker.enabled = idle;
    self.proxyButton.enabled = idle && (selected == self.proxyMode || self.subscription);

    NSString *title = @"未启用";
    if (active) title = self.proxyMode == KD_PROXY_TUN ? @"TUN 已启用" : @"系统代理已启用";
    NSString *action = !active ? @"启用" : (selected == self.proxyMode ? @"关闭" : @"切换至");
    NSString *detail;
    if (!self.subscription && !active) {
        detail = self.paired ? @"当前设备未分配代理订阅。需要使用代理时，请联系管理员。" :
                                @"请先完成设备接入。取得代理订阅后可在这里启用。";
    } else if (selected == KD_PROXY_TUN) {
        detail = self.proxyMode == KD_PROXY_TUN ? @"流量正在通过虚拟网卡按订阅规则分流。" :
                                                  @"TUN 通过虚拟网卡分流。首次启用时可能需要在 macOS 中批准后台项目。";
    } else {
        detail = self.proxyMode == KD_PROXY_SYSTEM ? @"使用 macOS 系统代理的应用已按订阅规则分流。" :
                                                     @"启用后，助手会自动设置 macOS 系统代理。";
    }
    self.proxyButton.title = [action stringByAppendingString:selected == KD_PROXY_TUN ? @" TUN" : @"系统代理"];
    self.proxyTitle.textColor = active ? success() : muted();
    setText(self.proxyTitle, title);
    setText(self.proxyStatus, detail);
}

- (void)updateProxyMode:(int)mode {
    self.proxyMode = mode;
    [self updateButtons];
}

- (void)pollProxy:(NSTimer *)timer {
    if (self.busy || self.quitting || self.proxyMode == KD_PROXY_INACTIVE) return;
    int mode = kdMacProxyMode();
    if (self.proxyMode == mode) return;
    int previousMode = self.proxyMode;
    [self updateProxyMode:mode];
    if (mode == KD_PROXY_INACTIVE) {
        NSString *notice = previousMode == KD_PROXY_TUN ? @"TUN 已停止。可重新启用或导出诊断日志。" :
                                                           @"系统代理已停止。可重新启用或导出诊断日志。";
        [self showNotice:notice failure:YES inField:self.proxyNotice];
    }
}

- (void)showNotice:(NSString *)message failure:(BOOL)failure inField:(NSTextField *)field {
    if (!field) return;
    setText(field, message);
    field.textColor = failure ? danger() : ink();
    showRow(field, message.length > 0);
}

- (void)showTroubleshooting:(NSString *)tip {
    setText(self.hint, tip);
    showRow(self.troubleshooting, tip.length > 0);
}

- (void)runAction:(int)action first:(NSString *)first second:(NSString *)second
           progress:(NSString *)progress inField:(NSTextField *)field {
    if (self.busy || self.quitting) return;
    self.busy = YES;
    self.operationNotice = field;
    self.currentAction = action;
    [self updateButtons];
    [self showNotice:progress failure:NO inField:field];
    kdMacAction(action, (char *)first.UTF8String, (char *)second.UTF8String);
}

- (void)resetChecksFrom:(NSUInteger)start through:(NSUInteger)end {
    NSArray<NSString *> *descriptions = checkDescriptions();
    for (NSUInteger row = start; row <= end; row++) {
        NSTextField *status = self.checkStatus[row];
        status.stringValue = @"待检查";
        status.textColor = muted();
        self.checkDetails[row].textColor = muted();
        setText(self.checkDetails[row], descriptions[row]);
        [self.checkOutcomes removeObjectForKey:@(row)];
    }
    [self renderCheckSummary];
}

- (void)resetAccessChecks {
    [self resetChecksFrom:KD_CHECK_DEVICE through:KD_CHECK_PROXY];
    [self showTroubleshooting:@""];
    [self showNotice:@"" failure:NO inField:self.accessNotice];
    [self showNotice:@"" failure:NO inField:self.modelNotice];
}

- (void)connect:(id)sender {
    if (self.busy || self.quitting) return;
    [self.window makeFirstResponder:nil];
    NSString *key = self.deviceKey.stringValue;
    self.deviceKey.stringValue = @"";
    [self resetAccessChecks];
    [self runAction:KD_CONNECT first:self.server.stringValue second:key
           progress:@"正在接入设备并测试连接…" inField:self.connectionNotice];
}

- (void)openSoftware:(id)sender {
    [self.window makeFirstResponder:nil];
    char *value = kdMacSoftwareURL((char *)self.server.stringValue.UTF8String);
    NSURL *url = value ? [NSURL URLWithString:str(value)] : nil;
    free(value);
    if (!url) {
        [self.window makeFirstResponder:self.server];
        [self showNotice:@"请填写有效的服务器地址，再打开软件下载。" failure:YES inField:self.connectionNotice];
    } else if (![NSWorkspace.sharedWorkspace openURL:url]) {
        [self showNotice:@"无法打开软件下载页面。" failure:YES inField:self.toolsNotice];
    }
}

- (void)checkUpdate:(id)sender {
    if (self.busy || self.quitting) return;
    [self.window makeFirstResponder:nil];
    self.busy = YES;
    self.operationNotice = self.toolsNotice;
    [self updateButtons];
    [self showNotice:@"正在检查更新…" failure:NO inField:self.toolsNotice];
    kdMacCheckUpdate((char *)self.server.stringValue.UTF8String);
}

- (void)recheckAccess:(id)sender {
    if (self.busy || self.quitting || !self.paired) return;
    [self resetAccessChecks];
    [self runAction:KD_RECHECK_ACCESS first:nil second:nil progress:@"正在检查设备接入…" inField:self.accessNotice];
}

- (void)openCodexConfigFolder:(id)sender {
    char *value = kdMacCodexConfigFolder();
    if (!value) {
        [self showNotice:@"无法访问 Codex 配置文件夹。" failure:YES inField:self.toolsNotice];
        return;
    }
    NSURL *folder = [NSURL fileURLWithPath:str(value) isDirectory:YES];
    free(value);
    BOOL opened = [NSWorkspace.sharedWorkspace openURL:folder];
    [self showNotice:opened ? @"" : @"无法打开 Codex 配置文件夹。" failure:!opened inField:self.toolsNotice];
}

- (void)recheckNetwork:(id)sender {
    self.networkChecking = YES;
    self.networkCheckButton.enabled = NO;
    kdMacRecheckNetwork();
}

- (void)proxyModeChanged:(id)sender {
    [self showNotice:@"" failure:NO inField:self.proxyNotice];
    [self renderProxy];
}

- (void)toggleProxy:(id)sender {
    int selected = [self selectedProxyMode];
    NSString *toggle = selected == self.proxyMode ? @"off" : @"on";
    NSString *mode = selected == KD_PROXY_TUN ? @"tun" : @"system";
    NSString *progress = [NSString stringWithFormat:@"正在%@…", self.proxyButton.title];
    [self runAction:KD_PROXY first:toggle second:mode progress:progress inField:self.proxyNotice];
}

- (void)restore:(id)sender {
    NSAlert *alert = [NSAlert new];
    alert.messageText = @"恢复 KeyDock 接入前的 Codex 设置？";
    alert.informativeText = @"将撤销接入助手管理的模型和提供商设置。恢复后，请完全退出 Codex，再打开并新建对话。";
    [alert addButtonWithTitle:@"恢复配置"];
    [alert addButtonWithTitle:@"取消"].keyEquivalent = @"\e";
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        if (response == NSAlertFirstButtonReturn) {
            [self showNotice:@"" failure:NO inField:self.modelNotice];
            [self runAction:KD_RESTORE first:nil second:nil progress:@"正在恢复 Codex 配置…" inField:self.toolsNotice];
        } else {
            [self showNotice:@"已取消恢复原 Codex 配置" failure:NO inField:self.toolsNotice];
        }
    }];
}

- (void)resetCodexLogin:(id)sender {
    if (self.busy || self.quitting || self.window.attachedSheet) return;
    char *value = kdMacCodexHome();
    NSString *home = str(value);
    free(value);
    if (!home.length) {
        [self showNotice:@"无法确定 Codex 目录，未执行重置。" failure:YES inField:self.toolsNotice];
        return;
    }
    NSAlert *alert = [NSAlert new];
    alert.alertStyle = NSAlertStyleWarning;
    alert.messageText = @"重置 Codex 登录？";
    alert.informativeText = [NSString stringWithFormat:
        @"请先完全退出 Codex，并关闭正在使用它的终端和编辑器。\n\n"
        @"仅处理当前 Codex 目录\n%@\n\n"
        @"将解除 KeyDock 接入，清除已保存的 Codex 账号和 API Key 登录信息。共用此目录的客户端需重新登录。\n"
        @"如需修改 config.toml，会先备份该文件。登录凭据不备份。使用系统凭据库时，Codex 可能撤销对应会话授权。\n\n"
        @"保留聊天记录、项目、Connect 设备授权和代理状态。", home];
    NSButton *cancel = [alert addButtonWithTitle:@"取消"];
    NSButton *reset = [alert addButtonWithTitle:@"重置登录"];
    cancel.keyEquivalent = @"\e";
    reset.keyEquivalent = @"";
    reset.hasDestructiveAction = YES;
    alert.window.defaultButtonCell = cancel.cell;
    alert.window.initialFirstResponder = cancel;
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        if (self.quitting) return;
        if (response != NSAlertSecondButtonReturn) {
            [self showNotice:@"已取消重置 Codex 登录。" failure:NO inField:self.toolsNotice];
            return;
        }
        [self runAction:KD_RESET_CODEX_LOGIN first:nil second:nil progress:@"正在重置 Codex 登录…" inField:self.toolsNotice];
    }];
}

- (void)exportLog:(id)sender {
    NSSavePanel *panel = [NSSavePanel savePanel];
    NSDateFormatter *formatter = [NSDateFormatter new];
    formatter.locale = [[NSLocale alloc] initWithLocaleIdentifier:@"en_US_POSIX"];
    formatter.dateFormat = @"yyyyMMdd-HHmmss";
    panel.nameFieldStringValue = [NSString stringWithFormat:@"KeyDockConnect-diagnostics-%@.txt", [formatter stringFromDate:NSDate.date]];
    panel.allowedContentTypes = @[UTTypePlainText];
    panel.canCreateDirectories = YES;
    [panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse result) {
        if (result == NSModalResponseOK) {
            [self runAction:KD_EXPORT first:panel.URL.path second:nil progress:@"正在导出诊断日志…" inField:self.toolsNotice];
        }
    }];
}
@end

void kdRunWindow(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        ui = [KDWindowController new];
        NSApp.delegate = ui;
        [NSApp run];
    }
}

void kdShowError(const char *message) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        [NSApp activateIgnoringOtherApps:YES];
        NSAlert *alert = [NSAlert new];
        alert.alertStyle = NSAlertStyleCritical;
        alert.messageText = @"KeyDock 接入助手";
        alert.informativeText = str(message);
        [alert runModal];
    }
}

void kdReopenWindow(void) {
    @autoreleasepool {
        [[NSDistributedNotificationCenter defaultCenter] postNotificationName:reopenNotification object:nil
                                                                       userInfo:nil deliverImmediately:YES];
    }
}

void kdSetState(const char *server, const char *device, const char *account, const char *activeModel,
                const char *assignedModel, const char *modelOptions, const char *modelOptionsError,
                unsigned long long modelEnrollment, int paired, int restorable, int subscription, int proxyMode,
                const char *updatedAt, int refreshFailed) {
    @autoreleasepool {
        NSString *initialServer = server ? str(server) : nil;
        NSString *deviceName = str(device), *accountName = str(account), *updated = str(updatedAt);
        NSString *active = str(activeModel), *assigned = str(assignedModel), *listError = str(modelOptionsError);
        NSData *optionsData = [str(modelOptions) dataUsingEncoding:NSUTF8StringEncoding];
        id decodedOptions = [NSJSONSerialization JSONObjectWithData:optionsData options:0 error:NULL];
        NSArray<NSDictionary *> *options = [decodedOptions isKindOfClass:NSArray.class] ? decodedOptions : @[];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting) return;
            if (initialServer) {
                ui.server.stringValue = initialServer;
                ui.busy = NO;
            }
            ui.paired = paired;
            ui.deviceKey.placeholderString = paired ? @"同一服务器可留空" : @"输入设备密钥";
            setText(ui.pairingStatus, paired ? @"已保存设备授权" : @"等待设备接入");
            ui.pairingStatus.textColor = paired ? success() : muted();
            NSString *identity = @"";
            if (paired && deviceName.length) {
                identity = accountName.length ? [NSString stringWithFormat:@"账号 %@ · 设备 %@", accountName, deviceName] :
                                                [@"设备 " stringByAppendingString:deviceName];
            }
            setText(ui.identity, identity);
            ui.identity.hidden = identity.length == 0;
            showRow(ui.connectionGuidance, !paired);
            ui.restorable = restorable;
            ui.subscription = subscription;
            [ui updateModels:options active:active assigned:assigned error:listError enrollment:modelEnrollment];
            [ui updateProxyMode:proxyMode];
            if (initialServer) [ui.window makeFirstResponder:paired ? ui.connectButton : ui.server];
            NSString *updatedText = updated.length ? [@"订阅最近更新  " stringByAppendingString:updated] : @"订阅尚未刷新";
            if (refreshFailed) updatedText = [updatedText stringByAppendingString:@"   ·   最近一次刷新失败"];
            ui.proxyUpdated.textColor = refreshFailed ? danger() : muted();
            setText(ui.proxyUpdated, updatedText);
            showRow(ui.proxyUpdated, subscription);
        });
    }
}

void kdChangeModelRefreshes(int change) {
    dispatch_async(dispatch_get_main_queue(), ^{
        ui.modelRefreshes = MAX(0, ui.modelRefreshes + change);
        if (!ui.quitting) [ui renderModels];
    });
}

void kdSetModelChecks(const char *checks, int running, int available) {
    @autoreleasepool {
        NSData *data = [str(checks) dataUsingEncoding:NSUTF8StringEncoding];
        id decoded = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
        NSArray<NSDictionary *> *rows = [decoded isKindOfClass:NSArray.class] ? decoded : @[];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting) return;
            if (running) ui.modelChecksRunning = YES;
            ui.modelChecksAvailable = available != 0;
            [ui updateModelChecks:rows];
        });
    }
}

void kdFinishModelChecks(const char *message, int failed) {
    @autoreleasepool {
        NSString *notice = str(message);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting) return;
            ui.busy = NO;
            ui.modelChecksRunning = NO;
            ui.modelChecksStopping = NO;
            [ui updateButtons];
            [ui showNotice:notice failure:failed inField:ui.modelCheckNotice];
        });
    }
}

void kdSetCheck(int row, const char *status, const char *message, const char *hint) {
    @autoreleasepool {
        NSString *outcome = str(status), *detail = str(message), *tip = str(hint);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting || row < 0 || (NSUInteger)row >= ui.checkStatus.count) return;
            if ([outcome isEqualToString:@"pending"]) {
                [ui.checkOutcomes removeObjectForKey:@(row)];
            } else {
                ui.checkOutcomes[@(row)] = outcome;
            }
            [ui renderCheckSummary];
            NSTextField *field = ui.checkStatus[row];
            NSString *passed = @"完成", *failed = @"失败", *skipped = @"跳过";
            if (row == KD_CHECK_GOOGLE) {
                passed = @"可访问";
                failed = @"无法访问";
            } else if (row == KD_CHECK_EGRESS) {
                passed = @"一致";
                skipped = @"未校验";
            }
            BOOL warning = [outcome isEqualToString:@"warning"];
            BOOL mismatch = row == KD_CHECK_EGRESS && warning;
            if ([outcome isEqualToString:@"ok"]) {
                field.stringValue = passed;
                field.textColor = success();
            } else if (mismatch) {
                field.stringValue = @"不一致";
                field.textColor = danger();
            } else if (warning) {
                field.stringValue = @"提示";
                field.textColor = accent();
            } else if ([outcome isEqualToString:@"failed"]) {
                field.stringValue = failed;
                field.textColor = danger();
            } else if ([outcome isEqualToString:@"pending"]) {
                field.stringValue = @"待检查";
                field.textColor = muted();
            } else {
                BOOL running = [outcome isEqualToString:@"running"];
                field.stringValue = running ? @"进行中" : skipped;
                field.textColor = running ? accent() : muted();
            }
            NSTextField *detailField = ui.checkDetails[row];
            setText(detailField, detail);
            detailField.textColor = mismatch ? danger() : muted();
            if (row == KD_CHECK_PROXY) [ui showTroubleshooting:tip];
            if (row == KD_CHECK_GOOGLE && [outcome isEqualToString:@"running"]) {
                ui.networkChecking = YES;
                ui.networkCheckButton.enabled = NO;
            } else if (row == KD_CHECK_EGRESS && ![outcome isEqualToString:@"running"]) {
                ui.networkChecking = NO;
                ui.networkCheckButton.enabled = YES;
            }
        });
    }
}

void kdSetProxyApprovalProgress(int waiting) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!ui.quitting && ui.busy) {
            NSString *message = waiting ? @"请在系统设置中允许 KeyDock Connect 在后台运行，批准后会自动继续。" :
                                          @"后台服务已获准，正在启用代理…";
            [ui showNotice:message failure:NO inField:ui.proxyNotice];
        }
    });
}

void kdFinishOperation(const char *message, int failed) {
    @autoreleasepool {
        NSString *notice = str(message);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting) return;
            ui.busy = NO;
            if (ui.operationNotice == ui.modelNotice && !failed) ui.pendingModel = nil;
            if (ui.currentAction == KD_RESET_CODEX_LOGIN) {
                // A partial reset also invalidates the previous local check results.
                [ui resetChecksFrom:KD_CHECK_CODEX through:KD_CHECK_MODEL];
                [ui showNotice:@"" failure:NO inField:ui.accessNotice];
                [ui showNotice:@"" failure:NO inField:ui.modelNotice];
                [ui showNotice:@"" failure:NO inField:ui.modelCheckNotice];
                [ui showNotice:failed ? @"" : @"如需恢复 KeyDock 接入，请点击「连接并测试」。"
                        failure:NO inField:ui.connectionNotice];
                if (!failed) {
                    ui.pendingModel = nil;
                    [ui.modelPicker selectItemAtIndex:0];
                }
            }
            [ui updateButtons];
            [ui showNotice:notice failure:failed inField:ui.operationNotice];
            ui.operationNotice = nil;
            if (ui.currentAction == KD_RESTORE && !failed) {
                [ui resetChecksFrom:KD_CHECK_CODEX through:KD_CHECK_MODEL];
                [ui showNotice:@"已恢复原 Codex 配置。请完全退出 Codex，再打开并新建对话。"
                        failure:NO inField:ui.connectionNotice];
            }
            ui.currentAction = 0;
        });
    }
}

void kdOfferUpdate(const char *version) {
    @autoreleasepool {
        NSString *release = str(version);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (ui.quitting) return;
            [ui reveal];
            [ui showNotice:[NSString stringWithFormat:@"发现新版本 v%@。", release] failure:NO inField:ui.toolsNotice];
            NSAlert *alert = [NSAlert new];
            alert.messageText = [NSString stringWithFormat:@"是否更新到 v%@？", release];
            alert.informativeText = @"更新将下载安装包，停止接入助手正在运行的代理，然后重启接入助手。";
            [alert addButtonWithTitle:@"在线更新"];
            [alert addButtonWithTitle:@"取消"].keyEquivalent = @"\e";
            [alert beginSheetModalForWindow:ui.window completionHandler:^(NSModalResponse response) {
                if (ui.quitting) return;
                BOOL accepted = response == NSAlertFirstButtonReturn;
                kdMacUpdateDecision(accepted ? 1 : 0);
                if (accepted) {
                    [ui showNotice:@"正在下载更新…" failure:NO inField:ui.toolsNotice];
                } else {
                    ui.busy = NO;
                    [ui updateButtons];
                    ui.operationNotice = nil;
                    [ui showNotice:@"已取消更新。" failure:NO inField:ui.toolsNotice];
                }
            }];
        });
    }
}

void kdSetUpdateProgress(const char *message) {
    @autoreleasepool {
        NSString *notice = str(message);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (!ui.quitting) [ui showNotice:notice failure:NO inField:ui.toolsNotice];
        });
    }
}

void kdRequestUpdateTermination(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (ui.quitting) return;
        ui.installingUpdate = YES;
        [ui showNotice:@"正在安装更新…" failure:NO inField:ui.toolsNotice];
        // The NSTerminateLater loop must be able to run the reply queued by Go.
        [NSApp performSelector:@selector(terminate:) withObject:nil afterDelay:0];
    });
}

void kdFinishTermination(const char *failure) {
    @autoreleasepool {
        NSString *message = str(failure);
        dispatch_async(dispatch_get_main_queue(), ^{
            if (!message.length) {
                [NSApp replyToApplicationShouldTerminate:YES];
                return;
            }
            kdMacResumeActions();
            ui.installingUpdate = NO;
            ui.quitting = NO;
            ui.busy = NO;
            ui.currentAction = 0;
            if (ui.modelChecksRunning) {
                ui.modelChecksRunning = NO;
                ui.modelChecksStopping = NO;
                [ui showNotice:@"已停止检测。" failure:NO inField:ui.modelCheckNotice];
            }
            [ui updateButtons];
            [ui showNotice:@"" failure:NO inField:ui.operationNotice];
            ui.operationNotice = nil;
            [ui showNotice:message failure:YES inField:ui.toolsNotice];
            [NSApp replyToApplicationShouldTerminate:NO];
            [ui reveal];
            kdMacRecheckNetwork();
        });
    }
}
