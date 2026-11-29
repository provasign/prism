import XCTest
@testable import Geo

final class ShapesTests: XCTestCase {
    func testTotalAdds() {
        XCTAssertTrue(total(Circle(), Square()) > 0)
        _ = helper()
    }
}
